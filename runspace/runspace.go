// Package runspace implements the PSRP RunspacePool state machine.
//
// A RunspacePool represents a pool of PowerShell runspaces on the remote server.
// It manages the lifecycle and state transitions required by the PSRP protocol.
//
// # State Machine
//
// The RunspacePool follows a strict state machine:
//
//	BeforeOpen → Opening → Opened → Closing → Closed
//	             ↓           ↓         ↓
//	             └─────→ Broken ←──────┘
//
// State transitions:
//   - BeforeOpen: Initial state, no connection established
//   - Opening: Capability exchange and initialization in progress
//   - Opened: Pool is ready for pipeline execution
//   - Closing: Close requested, cleanup in progress
//   - Closed: Pool is closed and cannot be reopened
//   - Broken: Error occurred, pool is in failed state
//
// # Message Exchange
//
// Opening sequence:
//  1. Client sends SESSION_CAPABILITY
//  2. Server responds with SESSION_CAPABILITY
//  3. Client sends INIT_RUNSPACEPOOL
//  4. Server responds with RUNSPACEPOOL_STATE (Opened)
//
// # Usage
//
//	pool := runspace.New(client, uuid.New())
//	pool.SetMinRunspaces(1)
//	pool.SetMaxRunspaces(5)
//
//	err := pool.Open(ctx)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer pool.Close(ctx)
//
// # Reference
//
// MS-PSRP Section 3.2.2: https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package runspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

var (
	// ErrInvalidState is returned when an operation is attempted in an invalid state.
	ErrInvalidState = errors.New("invalid runspace pool state")
	// ErrAlreadyOpen is returned when Open is called on an already opening/opened pool.
	ErrAlreadyOpen = errors.New("runspace pool already open")
	// ErrNotOpen is returned when an operation requires an open pool.
	ErrNotOpen = errors.New("runspace pool not open")
	// ErrClosed is returned when an operation is attempted on a closed pool.
	ErrClosed = errors.New("runspace pool is closed")
	// ErrBroken is returned when the pool is in a broken state.
	ErrBroken = errors.New("runspace pool is broken")
	// ErrProtocolViolation is returned when the server violates the PSRP protocol.
	ErrProtocolViolation = errors.New("protocol violation")
)

// Logger is an optional interface for debug logging.
// If not set, no logging is performed.
type Logger interface {
	// Printf formats and logs a debug message.
	Printf(format string, v ...interface{})
}

// NoOpLogger is a logger that does nothing.
type NoOpLogger struct{}

// Printf discards the supplied message.
func (NoOpLogger) Printf(_ string, _ ...interface{}) {}

// SecurityEventCallback is a function that receives security-relevant events.
// event: The type of event (e.g., "session_lifecycle")
// details: Map of event details
type SecurityEventCallback func(event string, details map[string]any)

// MultiplexedTransport represents a transport that can send data on different streams/channels.
// This is used by OutOfProcess transport (SSH) to separate session data from command data.
type MultiplexedTransport interface {
	// SendCommand sends a command creation packet.
	SendCommand(id uuid.UUID) error
	// SendPipelineData sends data associated with a specific pipeline.
	SendPipelineData(id uuid.UUID, data []byte) error
	// SendPipelineDataBatch sends multiple data slices for a pipeline in one
	// transport operation (e.g. one HTTP POST with multiple <rsp:Stream> elements).
	SendPipelineDataBatch(id uuid.UUID, dataSlices [][]byte) error
}

// State represents the current state of a RunspacePool.
type State int

const (
	// StateBeforeOpen is the initial state before the pool is opened.
	StateBeforeOpen State = iota
	// StateOpening indicates capability exchange and initialization in progress.
	StateOpening
	// StateConnecting indicates reconnection to an existing runspace pool.
	StateConnecting
	// StateOpened indicates the pool is ready for use.
	StateOpened
	// StateClosing indicates the pool is being closed.
	StateClosing
	// StateClosed indicates the pool is closed.
	StateClosed
	// StateDisconnected indicates the pool is disconnected but technically alive on server (persisted).
	StateDisconnected
	// StateBroken indicates an error occurred and the pool is in a failed state.
	StateBroken
)

const (
	// DefaultMaxFragmentSize is the maximum encoded PSRP fragment size.
	DefaultMaxFragmentSize = fragments.HeaderSize + fragments.MaxBlobSize

	// DefaultMaxConcurrentHostCalls limits outstanding callbacks, including
	// the callback currently executing.
	DefaultMaxConcurrentHostCalls = 64
)

// String returns a string representation of the state.
func (s State) String() string {
	switch s {
	case StateBeforeOpen:
		return "BeforeOpen"
	case StateOpening:
		return "Opening"
	case StateConnecting:
		return "Connecting"
	case StateOpened:
		return "Opened"
	case StateClosing:
		return "Closing"
	case StateClosed:
		return "Closed"
	case StateDisconnected:
		return "Disconnected"
	case StateBroken:
		return "Broken"
	default:
		return fmt.Sprintf("Unknown(%d)", s)
	}
}

// Pool represents a PSRP runspace pool.
// It manages the state machine and message exchange with the remote server.
type Pool struct {
	mu sync.RWMutex

	// Core fields
	id        uuid.UUID
	state     State
	transport io.ReadWriter

	// Config
	SkipHandshakeSend bool // If true, Open() skips sending handshake messages (for WSMan creationXml)

	// Configuration
	minRunspaces int
	maxRunspaces int
	initOptions  initOptions

	// Protocol state
	fragmentMu          sync.Mutex
	fragmenter          *fragments.Fragmenter
	sendSlot            chan struct{}
	readMu              sync.Mutex
	assembler           *fragments.Assembler
	maxReassembledBytes int

	// Per-stream capacity for pipelines created by this pool.
	pipelineChannelCapacity int

	// Negotiated capabilities
	serverProtocolVersion  string
	serverPSVersion        string
	applicationPrivateData []byte
	negotiatedMaxRunspaces int
	negotiatedMinRunspaces int

	// Availability monitoring
	availabilityMu          sync.RWMutex
	availableRunspaces      int
	availabilityCh          chan struct{}
	receivedAvailabilityMsg bool // Tracks if server sends RUNSPACE_AVAILABILITY messages

	// Outstanding RUNSPACE_AVAILABILITY calls, guarded by mu with the pool state.
	availabilityID      int64
	availabilityQueries map[int64]availabilityRequest

	// Host callback handling
	host                host.Host
	hostCallbackHandler *host.CallbackHandler

	// Debug logging
	logger     Logger
	slogLogger *slog.Logger

	// Security logging (NIST SP 800-92)
	securityCallback SecurityEventCallback
	sessionCrypto    sessionCrypto

	hostCallsMu sync.Mutex
	hostCalls   []hostCallJob

	// Pipelines
	pipelines sync.Map

	// Channels for message processing
	doneCh     chan struct{}
	userEvents chan *messages.Message

	// Lifecycle
	ctx            context.Context
	cancel         context.CancelFunc
	terminated     bool
	cleanupError   error              // Store the error that caused the breakdown
	cancelDispatch context.CancelFunc // One reader per attached transport.
	clientClosing  bool               // Close owns the remote acknowledgment.
}

// NewWithContext creates a new RunspacePool with the given context, transport, and ID.
// The context is used for cancellation propagation - when the parent context is canceled,
// the pool's internal operations will also be canceled.
// Cancellation interrupts transports supporting contextual I/O or deadlines.
// The caller must unblock a pending operation on a borrowed plain stream.
// The pool starts in StateBeforeOpen.
func NewWithContext(ctx context.Context, transport io.ReadWriter, id uuid.UUID) *Pool {
	defaultHost := host.NewNullHost()
	poolCtx, cancel := context.WithCancel(ctx)
	pool := &Pool{
		id:                  id,
		state:               StateBeforeOpen,
		transport:           transport,
		minRunspaces:        1,
		maxRunspaces:        1,
		initOptions:         initOptions{apartment: 2},
		host:                defaultHost,
		hostCallbackHandler: host.NewCallbackHandler(defaultHost),
		fragmenter:          fragments.NewFragmenter(DefaultMaxFragmentSize),
		assembler:           fragments.NewOrderedAssembler(0),
		maxReassembledBytes: fragments.DefaultMaxReassembledBytes,
		sendSlot:            make(chan struct{}, 1),
		doneCh:              make(chan struct{}),
		ctx:                 poolCtx,
		cancel:              cancel,
		logger:              NoOpLogger{}, // Initialize with no-op logger to prevent panic
	}
	context.AfterFunc(poolCtx, func() { pool.Fail(context.Cause(poolCtx)) })
	return pool
}

// New creates a new RunspacePool with the given transport and ID.
// The pool starts in StateBeforeOpen.
// For better lifecycle control, consider using NewWithContext instead.
func New(transport io.ReadWriter, id uuid.UUID) *Pool {
	return NewWithContext(context.Background(), transport, id)
}

// SetHost sets the host implementation for handling host callbacks.
// This allows the caller to provide a custom Host implementation for interactive sessions.
// A host may implement HandleHostCall(context.Context, *host.RemoteHostCall)
// *host.RemoteHostResponse to receive cancellation for its callbacks.
// Must be called before Open().
func (p *Pool) SetHost(h host.Host) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	if h == nil {
		h = host.NewNullHost()
	}
	p.host = h
	p.hostCallbackHandler = host.NewCallbackHandler(h)
	return nil
}

// SetLogger sets the logger for debug logging.
// This is optional - if not set, no logging is performed.
// Must be called before Open().
//
// Deprecated: Use SetSlogLogger instead.
func (p *Pool) SetLogger(logger Logger) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	p.logger = logger
	return nil
}

// SetSlogLogger sets the structured logger for debug logging.
// This uses the log/slog package for structured, context-aware logging.
// Must be called before Open().
func (p *Pool) SetSlogLogger(logger *slog.Logger) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	p.slogLogger = logger.With("runspace_id", p.id)
	return nil
}

// EnableDebugLogging enables debug logging to stderr using the standard log package.
func (p *Pool) EnableDebugLogging() {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Configure legacy logger
	p.logger = log.New(os.Stderr, "[psrp] ", log.LstdFlags)

	// Determine log level from environment variable
	level := slog.LevelDebug
	if env := os.Getenv("PSRP_LOG_LEVEL"); env != "" {
		switch strings.ToLower(env) {
		case "info":
			level = slog.LevelInfo
		case "warn":
			level = slog.LevelWarn
		case "error":
			level = slog.LevelError
		}
	}

	// Also configure slog to write to stderr in text format for backward compatibility
	p.slogLogger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	})).With("runspace_id", p.id)
}

// Host returns the host implementation associated with the runspace pool.
func (p *Pool) Host() host.Host {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.host
}

// ID returns the unique identifier of the runspace pool.
func (p *Pool) ID() uuid.UUID {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.id
}

// State returns the current state of the runspace pool.
func (p *Pool) State() State {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}

// ServerProtocolVersion returns the PSRP version advertised by the server,
// or an empty string when the transport supplied no capability information.
func (p *Pool) ServerProtocolVersion() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.serverProtocolVersion
}

// ApplicationPrivateData returns a copy of the server's opaque CLIXML
// application payload, or nil if the server did not provide one.
func (p *Pool) ApplicationPrivateData() []byte {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return bytes.Clone(p.applicationPrivateData)
}

// SetMessageID restores the high-water mark of the pool's outbound object IDs.
// The next ID allocated is greater than both id and the previous high-water mark.
func (p *Pool) SetMessageID(id uint64) {
	p.fragmentMu.Lock()
	defer p.fragmentMu.Unlock()
	p.fragmenter.SetObjectID(max(id, p.fragmenter.ObjectID()))
}

// CurrentMessageID reports the last allocated outbound object ID.
func (p *Pool) CurrentMessageID() uint64 {
	p.fragmentMu.Lock()
	defer p.fragmentMu.Unlock()
	return p.fragmenter.ObjectID()
}

// SetPipelineChannelCapacity sets the records buffered per stream for new
// and recovered pipelines. Call before opening the pool. Zero restores 100.
func (p *Pool) SetPipelineChannelCapacity(n int) error {
	if n < 0 || n > pipeline.MaxChannelCapacity {
		return fmt.Errorf("pipeline channel capacity must be between 0 and %d", pipeline.MaxChannelCapacity)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateBeforeOpen || p.cancelDispatch != nil {
		return ErrInvalidState
	}
	p.pipelineChannelCapacity = n
	return nil
}

// PipelineChannelCapacity returns the number of records buffered per stream.
func (p *Pool) PipelineChannelCapacity() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.pipelineChannelCapacity == 0 {
		return pipeline.DefaultChannelCapacity
	}
	return p.pipelineChannelCapacity
}

// SetMaxReassembledBytes sets the aggregate pool-reader payload limit before opening.
func (p *Pool) SetMaxReassembledBytes(size int) error {
	if size <= 0 {
		return errors.New("reassembly limit must be positive")
	}
	p.readMu.Lock()
	defer p.readMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateBeforeOpen || p.cancelDispatch != nil {
		return fmt.Errorf("%w: cannot set reassembly limit in state %s", ErrInvalidState, p.state)
	}
	p.maxReassembledBytes = size
	p.assembler = fragments.NewOrderedAssembler(size)
	return nil
}

// SetMinRunspaces sets the minimum number of runspaces in the pool.
// Must be called before Open().
func (p *Pool) SetMinRunspaces(minVal int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	if minVal < 1 {
		return fmt.Errorf("min runspaces must be >= 1, got %d", minVal)
	}
	p.minRunspaces = minVal
	return nil
}

// SetMaxRunspaces sets the maximum number of runspaces in the pool.
// Must be called before Open().
func (p *Pool) SetMaxRunspaces(maxVal int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state != StateBeforeOpen {
		return ErrInvalidState
	}
	if maxVal < 1 {
		return fmt.Errorf("max runspaces must be >= 1, got %d", maxVal)
	}
	p.maxRunspaces = maxVal
	return nil
}

// WaitForAvailability waits until at least minRunspaces are available in the pool.
// It returns immediately if the condition is already met.
// Returns an error if the context is canceled or the pool is not open.
func (p *Pool) WaitForAvailability(ctx context.Context, minRunspaces int) error {
	for {
		p.mu.RLock()
		state := p.state
		p.availabilityMu.Lock()
		if p.availabilityCh == nil {
			p.availabilityCh = make(chan struct{})
		}
		changed, count := p.availabilityCh, p.availableRunspaces
		p.availabilityMu.Unlock()
		p.mu.RUnlock()

		if err := p.ctx.Err(); err != nil {
			return err
		}
		if state != StateOpened {
			return fmt.Errorf("%w (state: %s)", ErrNotOpen, state)
		}
		if count >= minRunspaces {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-changed:
		}
	}
}

// notifyAvailabilityLocked wakes waiters so each can recheck state and count.
func (p *Pool) notifyAvailabilityLocked() {
	if p.availabilityCh != nil {
		close(p.availabilityCh)
		p.availabilityCh = nil
	}
}

func (p *Pool) updateAvailability(count int) {
	p.availabilityMu.Lock()
	p.receivedAvailabilityMsg = true
	p.availableRunspaces = count
	p.notifyAvailabilityLocked()
	p.availabilityMu.Unlock()
}

// RunspaceUtilization returns current runspace usage statistics.
// Returns (available, total) where:
//   - available: number of idle runspaces ready for new pipelines
//   - total: maximum runspaces configured for this pool
func (p *Pool) RunspaceUtilization() (available, total int) {
	p.mu.RLock()
	total = p.negotiatedMaxRunspaces
	if total == 0 {
		// If not negotiated yet, use configured max
		total = p.maxRunspaces
	}
	p.mu.RUnlock()

	p.availabilityMu.RLock()
	available = p.availableRunspaces
	p.availabilityMu.RUnlock()

	return available, total
}

// InitializeAvailabilityIfNeeded initializes availability to MaxRunspaces
// if the server hasn't sent any RUNSPACE_AVAILABILITY messages yet.
// This should be called after giving the server adequate time to send messages.
func (p *Pool) InitializeAvailabilityIfNeeded() {
	p.mu.RLock()
	maxRunspaces := p.maxRunspaces
	p.mu.RUnlock()
	p.availabilityMu.Lock()
	if !p.receivedAvailabilityMsg {
		p.availableRunspaces = maxRunspaces
		p.notifyAvailabilityLocked()
	}
	p.availabilityMu.Unlock()
}

// Open opens the runspace pool by performing the capability exchange and initialization.
//
// The opening sequence:
//  1. Transition to StateOpening
//  2. Send SESSION_CAPABILITY message
//  3. Receive SESSION_CAPABILITY response
//  4. Send INIT_RUNSPACEPOOL message
//  5. Receive RUNSPACEPOOL_STATE message (Opened)
//  6. Transition to StateOpened
func (p *Pool) Open(ctx context.Context) (err error) {
	p.mu.Lock()
	if state := p.state; state != StateBeforeOpen {
		p.mu.Unlock()
		switch state {
		case StateOpened, StateOpening:
			return ErrAlreadyOpen
		case StateClosed:
			return ErrClosed
		case StateBroken:
			return ErrBroken
		default:
			return fmt.Errorf("%w: cannot open from state %s", ErrInvalidState, state)
		}
	}
	p.setState(StateOpening)
	p.mu.Unlock()

	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	defer func() {
		if err != nil {
			p.cleanup(StateBroken, err)
		}
	}()

	// WSMan embeds both outbound messages in creationXml. Both transports
	// must still receive a capability response before Opened.
	if !p.SkipHandshakeSend {
		if err := p.sendSessionCapability(ctx); err != nil {
			return fmt.Errorf("send session capability: %w", err)
		}
	}
	if err := p.receiveSessionCapability(ctx); err != nil {
		return fmt.Errorf("receive session capability: %w", err)
	}
	if !p.SkipHandshakeSend {
		if err := p.sendInitRunspacePool(ctx); err != nil {
			return fmt.Errorf("send init runspace pool: %w", err)
		}
	}
	if err := p.waitForOpened(ctx, StateOpening, !p.SkipHandshakeSend); err != nil {
		return fmt.Errorf("wait for opened: %w", err)
	}
	return nil
}

// Connect reconnects to an existing runspace pool. The handshake uses the
// caller's deadline, or a 30-second timeout if ctx has no deadline.
func (p *Pool) Connect(ctx context.Context) (err error) {
	p.mu.Lock()
	if p.state != StateBeforeOpen {
		p.mu.Unlock()
		return ErrAlreadyOpen
	}
	p.setState(StateConnecting)
	p.mu.Unlock()

	if _, ok := ctx.Deadline(); !ok {
		var timeout context.CancelFunc
		ctx, timeout = context.WithTimeout(ctx, 30*time.Second)
		defer timeout()
	}
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	defer func() {
		if err != nil {
			p.cleanup(StateBroken, err)
		}
	}()

	if p.SkipHandshakeSend {
		p.InitializeAvailabilityIfNeeded()
		if err := p.finishOpening(ctx, StateConnecting, nil, true); err != nil {
			return err
		}
	} else {
		if err := p.sendSessionCapability(ctx); err != nil {
			return fmt.Errorf("send session capability: %w", err)
		}
		if err := p.sendConnectRunspacePool(ctx); err != nil {
			return fmt.Errorf("send connect runspace pool: %w", err)
		}
		if err := p.receiveSessionCapability(ctx); err != nil {
			return fmt.Errorf("receive connect capability: %w", err)
		}
		if err := p.waitForOpened(ctx, StateConnecting, true); err != nil {
			return fmt.Errorf("wait for connected pool: %w", err)
		}
	}
	return nil
}

func (p *Pool) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	operation, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	if p.ctx.Err() != nil {
		cancel()
	}
	return operation, func() {
		stop()
		cancel()
	}
}

// StartDispatchLoop starts the message dispatch loop.
// This should be called after configuring the transport when using creationXml flow
// (SkipHandshakeSend = true). For normal handshake flow, the loop is started automatically.
func (p *Pool) StartDispatchLoop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startDispatchLoopLocked()
}

func (p *Pool) startDispatchLoopLocked() {
	if ctx, err := p.dispatchContextLocked(); err == nil {
		go p.dispatchLoop(ctx)
	}
}

func (p *Pool) dispatchContextLocked() (context.Context, error) {
	if p.state != StateOpened || p.ctx.Err() != nil {
		return nil, ErrNotOpen
	}
	if p.cancelDispatch != nil {
		return nil, fmt.Errorf("%w: pool receiver already active", ErrInvalidState)
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.cancelDispatch = cancel
	return ctx, nil
}

// StartPoolReceiver reserves the pool stream and starts receiving pool messages.
// Use it after the handshake when each pipeline has its own ReceivePipeline
// stream. The transport must handle idle timeouts and unblock on cancellation.
//
// The channel receives one terminal error (nil on normal close or disconnect)
// and then closes. Wait for completion before replacing the transport.
func (p *Pool) StartPoolReceiver() (<-chan error, error) {
	p.mu.Lock()
	ctx, err := p.dispatchContextLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		p.receiveLoop(ctx, true)
		p.mu.RLock()
		cause := p.cleanupError
		if !p.terminated && p.state != StateDisconnected {
			// Parent cancellation can precede its cleanup callback.
			cause = context.Cause(p.ctx)
		}
		p.mu.RUnlock()
		done <- cause
		close(done)
	}()
	return done, nil
}

// ResumeOpened sets the pool state to Opened without sending any PSRP messages.
// This is used when reconnecting to an already-opened RunspacePool.
func (p *Pool) ResumeOpened() {
	p.mu.Lock()
	if p.ctx.Err() != nil || (p.state != StateBeforeOpen && p.state != StateDisconnected) {
		p.mu.Unlock()
		return
	}
	notify := p.markOpenedLocked()
	p.mu.Unlock()
	notify()
}

func (p *Pool) markOpenedLocked() func() {
	p.setState(StateOpened)
	cb, logger := p.securityCallback, p.logger
	details := map[string]any{
		"pool_id":       p.id.String(),
		"protocol_ver":  p.serverProtocolVersion,
		"ps_version":    p.serverPSVersion,
		"max_runspaces": p.negotiatedMaxRunspaces,
	}
	return func() {
		notifySessionLifecycle(cb, "open", "success", details)
		logger.Printf("RunspacePool %s opened successfully", p.id)
	}
}

func (p *Pool) finishOpening(
	ctx context.Context, expected State, stateInfo *runspacePoolStateInfo, startDispatch bool,
) error {
	p.mu.Lock()
	if err := errors.Join(ctx.Err(), p.ctx.Err()); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.state != expected {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot finish opening from state %s", ErrInvalidState, state)
	}
	p.negotiatedMinRunspaces = p.minRunspaces
	p.negotiatedMaxRunspaces = p.maxRunspaces
	if stateInfo != nil {
		if stateInfo.MinRunspaces > 0 {
			p.negotiatedMinRunspaces = stateInfo.MinRunspaces
		}
		if stateInfo.MaxRunspaces > 0 {
			p.negotiatedMaxRunspaces = stateInfo.MaxRunspaces
		}
	}
	notify := p.markOpenedLocked()
	if startDispatch {
		p.startDispatchLoopLocked()
	}
	p.mu.Unlock()
	notify()
	return nil
}

// AdoptPipeline registers an existing pipeline with the runspace pool.
// This is used for recovering disconnected pipelines where the ID is known.
// The pipeline must have been created with NewWithID.
func (p *Pool) AdoptPipeline(pl *pipeline.Pipeline) error {
	_, err := p.registerPipeline(pl, true)
	return err
}

// Pipeline returns the active pipeline with the specified ID, if registered.
func (p *Pool) Pipeline(id uuid.UUID) (*pipeline.Pipeline, bool) {
	value, ok := p.pipelines.Load(id)
	if !ok {
		return nil, false
	}
	return value.(*pipeline.Pipeline), true
}

// GetActivePipelineIDs returns the list of IDs for all currently tracked pipelines.
func (p *Pool) GetActivePipelineIDs() []uuid.UUID {
	var ids []uuid.UUID
	p.pipelines.Range(func(key, _ interface{}) bool {
		if id, ok := key.(uuid.UUID); ok {
			ids = append(ids, id)
		}
		return true
	})
	return ids
}

// SetTransport updates the underlying transport for the RunspacePool.
// This is used during reconnection scenarios where the physical connection (e.g. socket)
// has been re-established and needs to be swapped in before PSRP reconnection handshake.
func (p *Pool) SetTransport(t io.ReadWriter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == StateDisconnected {
		// The replacement stream can reuse object IDs from the detached reader.
		p.assembler = fragments.NewOrderedAssembler(p.maxReassembledBytes)
	}
	p.transport = t
}

// ProcessConnectResponse validates the PSRP messages in a WSMan connect response.
// The pool becomes ready only after a complete, successful negotiation.
func (p *Pool) ProcessConnectResponse(data []byte) error {
	p.mu.RLock()
	limit := p.maxReassembledBytes
	p.mu.RUnlock()
	assembler := fragments.NewOrderedAssembler(limit)
	reader := bytes.NewReader(data)
	var reply connectReply
	for reader.Len() > 0 {
		msg, err := readMessage(reader, assembler)
		if err != nil {
			return fmt.Errorf("decode connect response: %w", err)
		}
		if validationErr := p.validateIncomingIdentity(msg); validationErr != nil {
			return validationErr
		}
		if err := reply.read(msg); err != nil {
			return err
		}
	}
	if assembler.Pending() != 0 {
		return fmt.Errorf("decode connect response: %w", fragments.ErrIncompleteMessage)
	}
	if reply.capability == nil || !reply.initialized {
		return fmt.Errorf("%w: incomplete connect negotiation", ErrProtocolViolation)
	}
	p.mu.Lock()
	if err := p.ctx.Err(); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.state != StateBeforeOpen && p.state != StateConnecting {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot process connect response from state %s", ErrInvalidState, state)
	}
	p.serverProtocolVersion = reply.capability.ProtocolVersion
	p.serverPSVersion = reply.capability.PSVersion
	p.applicationPrivateData = reply.applicationData
	p.applyConnectLimitsLocked(reply.minRunspaces, reply.maxRunspaces)

	notify := p.markOpenedLocked()
	p.mu.Unlock()
	notify()
	return nil
}

type connectReply struct {
	initialized     bool
	applicationData []byte
	capability      *capabilityData
	minRunspaces    int
	maxRunspaces    int
}

func (r *connectReply) read(msg *messages.Message) error {
	if r.capability == nil && msg.Type != messages.MessageTypeSessionCapability {
		return fmt.Errorf("%w: expected SESSION_CAPABILITY, got %v", ErrProtocolViolation, msg.Type)
	}
	switch msg.Type {
	case messages.MessageTypeSessionCapability:
		if r.capability != nil {
			return fmt.Errorf("%w: duplicate SESSION_CAPABILITY", ErrProtocolViolation)
		}
		capability, err := parseCapabilityData(msg.Data)
		if err != nil {
			return fmt.Errorf("parse connect capability: %w", err)
		}
		if !strings.HasPrefix(capability.ProtocolVersion, "2.") {
			return fmt.Errorf("%w: unsupported connect protocol version %q", ErrProtocolViolation, capability.ProtocolVersion)
		}
		r.capability = capability
	case messages.MessageTypeRunspacePoolInitData:
		if r.initialized {
			return fmt.Errorf("%w: duplicate RUNSPACEPOOL_INIT_DATA", ErrProtocolViolation)
		}
		var err error
		r.minRunspaces, r.maxRunspaces, err = parseConnectInitData(msg.Data)
		r.initialized = err == nil
		return err
	case messages.MessageTypeRunspacePoolState:
		state, err := parseRunspacePoolState(msg.Data)
		if err != nil {
			return fmt.Errorf("parse connect state: %w", err)
		}
		if state.State != messages.RunspacePoolStateOpened {
			return fmt.Errorf("%w: connect returned pool state %d", ErrProtocolViolation, state.State)
		}
	case messages.MessageTypeApplicationPrivate:
		r.applicationData = msg.Data
	default:
		return fmt.Errorf("%w: unexpected connect response type %v", ErrProtocolViolation, msg.Type)
	}
	return nil
}

// ReceiveApplicationPrivateData completes the shell-level Receive following
// WSMan Connect (MS-PSRP 4.1.2). The application payload is opaque.
func (p *Pool) ReceiveApplicationPrivateData(ctx context.Context) ([]byte, error) {
	p.mu.RLock()
	state, receiving := p.state, p.cancelDispatch != nil
	p.mu.RUnlock()
	if state != StateOpened {
		return nil, ErrNotOpen
	}
	if receiving {
		return nil, fmt.Errorf("%w: pool receiver already active", ErrInvalidState)
	}
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	msg, err := p.receiveMessage(ctx)
	if err != nil {
		return nil, fmt.Errorf("receive application private data: %w", err)
	}
	if err := p.validateIncomingIdentity(msg); err != nil {
		return nil, err
	}
	if msg.Type != messages.MessageTypeApplicationPrivate {
		return nil, fmt.Errorf("%w: expected application private data for reconnected pool", ErrProtocolViolation)
	}
	p.mu.Lock()
	p.applicationPrivateData = bytes.Clone(msg.Data)
	p.mu.Unlock()
	return msg.Data, nil
}

// Both limits are optional in MS-PSRP 2.2.2.30. Keep the configured fallback
// for an omitted value unless it would contradict the server's other limit.
func (p *Pool) applyConnectLimitsLocked(minVal, maxVal int) {
	if minVal > 0 {
		p.minRunspaces = minVal
		p.maxRunspaces = max(p.maxRunspaces, minVal)
	}
	if maxVal > 0 {
		p.maxRunspaces = maxVal
		p.minRunspaces = min(p.minRunspaces, maxVal)
	}
	p.negotiatedMinRunspaces = p.minRunspaces
	p.negotiatedMaxRunspaces = p.maxRunspaces
}

func parseConnectInitData(data []byte) (minRunspaces, maxRunspaces int, err error) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	objs, err := deser.Deserialize(data)
	if err != nil {
		return 0, 0, fmt.Errorf("parse connect initialization: %w", err)
	}
	if len(objs) == 1 {
		if obj, ok := objs[0].(*serialization.PSObject); ok {
			limit := func(name string) (int32, bool) {
				raw, present := obj.Get(name)
				value, valid := raw.(int32)
				return value, !present || (valid && value > 0)
			}
			minVal, minOK := limit("MinRunspaces")
			maxVal, maxOK := limit("MaxRunspaces")
			if minOK && maxOK && (maxVal == 0 || maxVal >= minVal) {
				return int(minVal), int(maxVal), nil
			}
		}
	}
	return 0, 0, fmt.Errorf("%w: invalid runspace counts in connect initialization", ErrProtocolViolation)
}

// Disconnect disconnects the transport without closing the runspace pool on the server.
// This allows the session to remain alive for later reconnection.
func (p *Pool) Disconnect() error {
	p.mu.Lock()
	if state := p.state; state != StateOpened {
		p.mu.Unlock()
		return fmt.Errorf("cannot disconnect from state %s", state)
	}
	// Transition to Disconnected
	p.setState(StateDisconnected)
	p.closeUserEventsLocked()
	if p.cancelDispatch != nil {
		p.cancelDispatch()
		p.cancelDispatch = nil
	}
	transport := p.transport
	p.mu.Unlock()

	p.pipelines.Range(func(_, value any) bool {
		value.(*pipeline.Pipeline).Disconnect()
		return true
	})
	// Closing the transport stops the physical reader without sending a PSRP close message.
	if closer, ok := transport.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// Close closes the runspace pool. A transport that implements CloseRunspace
// owns the remote close exchange. Other transports are closed by their caller.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	switch p.state {
	case StateClosed:
		err := p.cleanupError
		p.mu.Unlock()
		return err
	case StateBroken:
		p.mu.Unlock()
		return nil
	case StateClosing:
		p.mu.Unlock()
		select {
		case <-p.doneCh:
			p.mu.RLock()
			err := p.cleanupError
			p.mu.RUnlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	case StateOpened:
		p.clientClosing = true
		p.setState(StateClosing)
	case StateOpening, StateConnecting, StateDisconnected:
		p.setState(StateClosing)
		p.mu.Unlock()
		p.cleanup(StateClosed, nil)
		return nil
	default:
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot close from state %s", ErrInvalidState, state)
	}
	transport := p.transport
	p.mu.Unlock()

	err := ctx.Err()
	if closer, ok := transport.(interface {
		CloseRunspace(context.Context, uuid.UUID) error
	}); ok && err == nil {
		closeCtx, cancel := p.operationContext(ctx)
		defer cancel()
		if closeErr := closer.CloseRunspace(closeCtx, p.id); closeErr != nil {
			err = fmt.Errorf("close remote runspace: %w", closeErr)
		}
	}
	if err != nil {
		p.cleanup(StateBroken, err)
	} else {
		p.cleanup(StateClosed, nil)
	}
	<-p.doneCh
	p.mu.RLock()
	firstErr := p.cleanupError
	p.mu.RUnlock()
	if firstErr == nil {
		return err
	}
	return firstErr
}

// setState transitions to a new state (caller must hold p.mu).
func (p *Pool) setState(newState State) {
	p.state = newState
	p.availabilityMu.Lock()
	if newState != StateOpened {
		for id, request := range p.availabilityQueries {
			delete(p.availabilityQueries, id)
			if request.result != nil {
				close(request.result)
			}
		}
	}
	p.notifyAvailabilityLocked()
	p.availabilityMu.Unlock()
}

// sendSessionCapability sends the SESSION_CAPABILITY message to the server.
func (p *Pool) sendSessionCapability(ctx context.Context) error {
	msg := p.createSessionCapabilityMessage()
	return p.sendMessage(ctx, msg)
}

// ClientProtocolVersion is the PSRP version advertised during pool creation
// in both SESSION_CAPABILITY and the transport's startup options.
const ClientProtocolVersion = "2.3"

func (p *Pool) createSessionCapabilityMessage() *messages.Message {
	// SESSION_CAPABILITY uses raw <Obj> without <Objs> wrapper per MS-PSRP
	// XML must be compact (no whitespace) for OutOfProcess transport
	capabilityData := []byte(`<Obj RefId="0"><MS><Version N="protocolversion">` + ClientProtocolVersion + `</Version>` +
		`<Version N="PSVersion">2.0</Version><Version N="SerializationVersion">1.1.0.1</Version></MS></Obj>`)

	return messages.NewSessionCapability(p.id, capabilityData)
}

// receiveSessionCapability receives and validates the server's SESSION_CAPABILITY response.
func (p *Pool) receiveSessionCapability(ctx context.Context) error {
	msg, err := p.receiveMessage(ctx)
	if err != nil {
		return err
	}
	if validationErr := p.validateIncomingIdentity(msg); validationErr != nil {
		return validationErr
	}

	if msg.Type != messages.MessageTypeSessionCapability {
		return fmt.Errorf("%w: expected SESSION_CAPABILITY, got %v", ErrProtocolViolation, msg.Type)
	}

	// Parse the capability data
	caps, err := parseCapabilityData(msg.Data)
	if err != nil {
		return fmt.Errorf("parse capability data: %w", err)
	}

	// Validate protocol version
	if caps.ProtocolVersion == "" {
		return fmt.Errorf("%w: server did not provide protocol version", ErrProtocolViolation)
	}

	// Check if protocol version is compatible (we support 2.x)
	if !strings.HasPrefix(caps.ProtocolVersion, "2.") {
		return fmt.Errorf(
			"%w: incompatible protocol version: server=%s, client=%s",
			ErrProtocolViolation, caps.ProtocolVersion, ClientProtocolVersion)
	}

	// Store negotiated capabilities
	p.mu.Lock()
	p.serverProtocolVersion = caps.ProtocolVersion
	p.serverPSVersion = caps.PSVersion
	p.mu.Unlock()

	return nil
}

// sendConnectRunspacePool sends the CONNECT_RUNSPACEPOOL message (blocking).
func (p *Pool) sendConnectRunspacePool(ctx context.Context) error {
	return p.sendMessage(ctx, p.createConnectRunspacePoolMessage())
}

func (p *Pool) createConnectRunspacePoolMessage() *messages.Message {
	// Omitting counts requests the existing minimum and maximum.
	return messages.NewConnectRunspacePool(p.id, []byte(`<S></S>`))
}

// sendInitRunspacePool sends the INIT_RUNSPACEPOOL message to the server.
func (p *Pool) sendInitRunspacePool(ctx context.Context) error {
	p.mu.RLock()
	minRunspaces := p.minRunspaces
	maxRunspaces := p.maxRunspaces
	p.mu.RUnlock()

	msg, err := p.createInitRunspacePoolMessage(minRunspaces, maxRunspaces)
	if err != nil {
		return err
	}
	return p.sendMessage(ctx, msg)
}

func (p *Pool) createInitRunspacePoolMessage(minRunspaces, maxRunspaces int) (*messages.Message, error) {
	if minRunspaces < 1 || minRunspaces > math.MaxInt32 || maxRunspaces < 1 || maxRunspaces > math.MaxInt32 {
		return nil, fmt.Errorf("runspace counts out of range: minimum %d, maximum %d", minRunspaces, maxRunspaces)
	}
	p.mu.RLock()
	h, opts := p.host, p.initOptions
	p.mu.RUnlock()
	hostInfo := serialization.HostInfoToPSObject(host.Info(h))
	serializer := serialization.NewSerializer()
	defer serializer.Close()
	initData, err := serializer.SerializeRaw(&serialization.PSObject{Members: map[string]any{
		"MinRunspaces": int32(minRunspaces),
		"MaxRunspaces": int32(maxRunspaces),
		"PSThreadOptions": initEnum("System.Management.Automation.Runspaces.PSThreadOptions",
			opts.thread, "Default", "UseNewThread", "ReuseThread", "UseCurrentThread"),
		"ApartmentState":       initEnum("System.Threading.ApartmentState", opts.apartment, "STA", "MTA", "Unknown"),
		"HostInfo":             hostInfo,
		"ApplicationArguments": opts.arguments,
	}})
	if err != nil {
		return nil, fmt.Errorf("serialize runspace pool initialization: %w", err)
	}
	return messages.NewInitRunspacePool(p.id, initData), nil
}

// AvailableRunspaces returns the last known count of available runspaces.
func (p *Pool) AvailableRunspaces() int {
	p.availabilityMu.RLock()
	defer p.availabilityMu.RUnlock()
	return p.availableRunspaces
}

// waitForOpened waits for the RUNSPACEPOOL_STATE message indicating the pool is opened.
func (p *Pool) waitForOpened(ctx context.Context, expected State, startDispatch bool) error {
	var initialized bool
	for {
		msg, err := p.receiveMessageWithHostCallbacks(ctx)
		if err != nil {
			return err
		}

		switch msg.Type {
		case messages.MessageTypeApplicationPrivate:
			p.mu.Lock()
			p.applicationPrivateData = msg.Data
			p.mu.Unlock()
		case messages.MessageTypeRunspacePoolInitData:
			if expected != StateConnecting || initialized {
				return fmt.Errorf("%w: unexpected RUNSPACEPOOL_INIT_DATA", ErrProtocolViolation)
			}
			minVal, maxVal, err := parseConnectInitData(msg.Data)
			if err != nil {
				return err
			}
			p.mu.Lock()
			p.applyConnectLimitsLocked(minVal, maxVal)
			p.mu.Unlock()
			initialized = true

		case messages.MessageTypeRunspacePoolState:
			// Parse the state message
			stateInfo, err := parseRunspacePoolState(msg.Data)
			if err != nil {
				return fmt.Errorf("parse runspace pool state: %w", err)
			}

			// Verify the state is Opened
			if stateInfo.State != messages.RunspacePoolStateOpened {
				return fmt.Errorf("%w: expected state Opened, got %d", ErrInvalidState, stateInfo.State)
			}

			return p.finishOpening(ctx, expected, stateInfo, startDispatch)

		default:
			return fmt.Errorf("%w: expected RUNSPACEPOOL_STATE, got %v", ErrProtocolViolation, msg.Type)
		}
	}
}

// SendMessage sends a PSRP message to the server (implements pipeline.Transport).
func (p *Pool) SendMessage(ctx context.Context, msg *messages.Message) error {
	return p.sendMessage(ctx, msg)
}

// SendMessages sends multiple PSRP messages, batching them into a single
// transport operation when supported (implements pipeline.Transport).
func (p *Pool) SendMessages(ctx context.Context, msgs []*messages.Message) error {
	return p.sendMessages(ctx, msgs)
}

// CreatePipeline creates a new pipeline in the runspace pool.
// Note: For creationXml flow, call StartDispatchLoop() after configuring the transport.
func (p *Pool) CreatePipeline(command string) (*pipeline.Pipeline, error) {
	return p.CreatePipelineContext(p.ctx, command)
}

// CreatePipelineContext limits command registration and acknowledgment to
// the caller's budget. After creation the pipeline has its own lifetime.
func (p *Pool) CreatePipelineContext(ctx context.Context, command string) (*pipeline.Pipeline, error) {
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	return p.createPipeline(ctx, pipeline.New(p, p.id, command))
}

// CreatePipelineBuilder creates a new pipeline builder in the runspace pool.
func (p *Pool) CreatePipelineBuilder() (*pipeline.Pipeline, error) {
	return p.createPipeline(p.ctx, pipeline.NewBuilder(p, p.id))
}

func (p *Pool) createPipeline(ctx context.Context, pl *pipeline.Pipeline) (*pipeline.Pipeline, error) {
	transport, err := p.registerPipeline(pl, false)
	if err != nil {
		pl.Fail(err)
		return nil, err
	}
	if err := sendCommand(ctx, transport, pl.ID()); err != nil {
		err = fmt.Errorf("send command creation: %w", err)
		pl.Fail(err)
		return nil, err
	}

	if err := pl.Context().Err(); err != nil {
		return nil, pl.Wait()
	}
	return pl, nil
}

func sendCommand(ctx context.Context, transport io.ReadWriter, id uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if mux, ok := transport.(interface {
		SendCommandContext(context.Context, uuid.UUID) error
	}); ok {
		return mux.SendCommandContext(ctx, id)
	}
	if mux, ok := transport.(interface{ SendCommand(uuid.UUID) error }); ok {
		return mux.SendCommand(id)
	}
	return nil
}

// SignalPipeline asks the owning transport to stop one command.
func (p *Pool) SignalPipeline(ctx context.Context, id uuid.UUID) error {
	p.mu.RLock()
	transport, state := p.transport, p.state
	p.mu.RUnlock()
	if state != StateOpened {
		return ErrNotOpen
	}
	signaler, ok := transport.(interface {
		SignalPipeline(context.Context, uuid.UUID) error
	})
	if !ok {
		return errors.ErrUnsupported
	}
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	return signaler.SignalPipeline(ctx, id)
}

func (p *Pool) registerPipeline(pl *pipeline.Pipeline, allowConnecting bool) (io.ReadWriter, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	stateAllowsRegistration := p.state == StateOpened || (allowConnecting && p.state == StateConnecting)
	if !stateAllowsRegistration || p.ctx.Err() != nil {
		return nil, ErrNotOpen
	}
	if err := pl.Context().Err(); err != nil {
		return nil, err
	}
	if _, exists := p.pipelines.LoadOrStore(pl.ID(), pl); exists {
		return nil, fmt.Errorf("pipeline %s already exists", pl.ID())
	}
	if p.slogLogger != nil {
		pl.SetSlogLogger(p.slogLogger)
	}
	stop := context.AfterFunc(p.ctx, pl.Cancel)
	pl.OnDone(func() {
		p.pipelines.CompareAndDelete(pl.ID(), pl)
		stop()
	})
	return p.transport, nil
}

func canDispatch(state State) bool {
	return state != StateClosed && state != StateBroken && state != StateDisconnected
}

func (p *Pool) validateIncomingIdentity(msg *messages.Message) error {
	if msg.Destination != messages.DestinationClient {
		return fmt.Errorf("%w: server message %#x has destination %d", ErrProtocolViolation, msg.Type, msg.Destination)
	}
	// PowerShell may use a zero runspace ID for capability and session keys.
	zeroSessionID := msg.RunspaceID == uuid.Nil && (msg.Type == messages.MessageTypeSessionCapability ||
		msg.Type == messages.MessageTypeEncryptedSessionKey || msg.Type == messages.MessageTypePublicKeyRequest)
	if !zeroSessionID && msg.RunspaceID != p.id {
		return fmt.Errorf("%w: server message %#x belongs to a different pool", ErrProtocolViolation, msg.Type)
	}
	switch msg.Type {
	case messages.MessageTypeSessionCapability, messages.MessageTypeRunspacePoolState,
		messages.MessageTypeApplicationPrivate, messages.MessageTypeRunspacePoolInitData,
		messages.MessageTypeRunspaceAvailability, messages.MessageTypeRunspaceHostCall,
		messages.MessageTypeUserEvent, messages.MessageTypePublicKeyRequest, messages.MessageTypeEncryptedSessionKey:
		if msg.PipelineID != uuid.Nil {
			return fmt.Errorf("%w: pool message %#x has a pipeline ID", ErrProtocolViolation, msg.Type)
		}
	case messages.MessageTypePipelineOutput,
		messages.MessageTypeErrorRecord, messages.MessageTypeWarningRecord, messages.MessageTypeDebugRecord,
		messages.MessageTypeVerboseRecord, messages.MessageTypeProgressRecord, messages.MessageTypeInformationRecord,
		messages.MessageTypePipelineHostCall:
		if msg.PipelineID == uuid.Nil {
			return fmt.Errorf("%w: pipeline message %#x has no pipeline ID", ErrProtocolViolation, msg.Type)
		}
	}
	return nil
}

// dispatchLoop processes incoming messages and routes them to pipelines.
func (p *Pool) dispatchLoop(ctx context.Context) {
	p.receiveLoop(ctx, false)
}

func (p *Pool) receiveLoop(ctx context.Context, poolOnly bool) {
	for canDispatch(p.State()) {
		msg, err := p.receiveMessage(ctx)
		// A detached reader may return after a new transport is installed.
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !canDispatch(p.State()) {
				return
			}
			if !poolOnly && retryReadTimeout(err) {
				continue
			}
			if p.finishCleanup(ctx, StateBroken, err, true) {
				p.logError("[dispatch] fatal error (%T)", err)
			}
			return
		}
		if validationErr := p.validateIncomingIdentity(msg); validationErr != nil {
			p.failProtocol(ctx, validationErr)
			return
		}
		p.logf("[dispatch] received message type=0x%08X pipeline=%s", uint32(msg.Type), msg.PipelineID)
		// A caller's logger can block across disconnect and reattachment.
		if ctx.Err() != nil {
			return
		}
		if msg.PipelineID != uuid.Nil {
			if poolOnly {
				p.failProtocol(ctx, fmt.Errorf("%w: pipeline message on pool stream", ErrProtocolViolation))
				return
			}
			p.dispatchPipelineMessage(msg)
			continue
		}

		stop, err := p.dispatchPoolMessage(ctx, msg)
		if err != nil {
			p.failProtocol(ctx, err)
			return
		}
		if stop {
			return
		}
	}
}

func retryReadTimeout(err error) bool {
	return !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && isTimeoutError(err)
}

func (p *Pool) dispatchPipelineMessage(msg *messages.Message) {
	pl, ok := p.Pipeline(msg.PipelineID)
	if !ok {
		p.logf("[dispatch] pipeline %s not found", msg.PipelineID)
		return
	}
	if err := pl.HandleMessage(msg); err != nil {
		p.logError("[dispatch] HandleMessage failed (%T)", err)
		pl.Fail(err)
	}
}

// dispatchPoolMessage returns true when the receive loop should stop.
func (p *Pool) dispatchPoolMessage(ctx context.Context, msg *messages.Message) (bool, error) {
	state := p.State()
	if !canDispatch(state) {
		return false, nil
	}
	if state != StateOpened && msg.Type != messages.MessageTypeRunspacePoolState &&
		msg.Type != messages.MessageTypeUserEvent {
		return true, fmt.Errorf("%w: message %#x in state %s", ErrProtocolViolation, msg.Type, state)
	}
	switch msg.Type {
	case messages.MessageTypePipelineState:
		// Ignore pool-targeted state notifications (MS-PSRP 3.1.5.4.21).
		return false, nil
	case messages.MessageTypeUserEvent:
		p.deliverUserEvent(ctx, msg)
	case messages.MessageTypePublicKeyRequest, messages.MessageTypeEncryptedSessionKey:
		return false, p.handleSessionKey(ctx, msg)
	case messages.MessageTypeSessionCapability:
		return false, fmt.Errorf("%w: unexpected SESSION_CAPABILITY after negotiation", ErrProtocolViolation)

	case messages.MessageTypeRunspaceHostCall:
		return false, p.enqueueHostCall(hostCallJob{
			ctx: ctx, msg: msg, allowExchange: true,
			complete: func(err error) {
				if err != nil && ctx.Err() == nil {
					p.failProtocol(ctx, fmt.Errorf("host call failed: %w", err))
				}
			},
		})

	case messages.MessageTypeRunspacePoolState:
		return p.handlePoolState(ctx, msg.Data)

	case messages.MessageTypeRunspaceAvailability:
		reply, err := parseRunspaceAvailability(msg.Data)
		if err != nil {
			return true, fmt.Errorf("%w: %w", ErrProtocolViolation, err)
		}
		p.completeAvailabilityQuery(reply)
	default:
		return true, fmt.Errorf("%w: unexpected pool message %#x", ErrProtocolViolation, msg.Type)
	}
	return false, nil
}

func (p *Pool) handlePoolState(ctx context.Context, data []byte) (bool, error) {
	stateInfo, err := parseRunspacePoolState(data)
	if err != nil {
		return true, fmt.Errorf("%w: parse pool state: %w", ErrProtocolViolation, err)
	}
	switch stateInfo.State {
	case messages.RunspacePoolStateOpened:
		if p.State() != StateOpened {
			return true, fmt.Errorf("%w: cannot reopen a closing pool", ErrProtocolViolation)
		}
	case messages.RunspacePoolStateClosing:
		p.mu.Lock()
		if ctx.Err() == nil && p.state == StateOpened {
			p.setState(StateClosing)
		}
		p.mu.Unlock()
	case messages.RunspacePoolStateDisconnected:
		return true, p.Disconnect()
	case messages.RunspacePoolStateClosed:
		// During a client-initiated close, PowerShell can send this
		// notice before the transport acknowledgment.
		p.finishCleanup(ctx, StateClosed, nil, true)
		return true, nil

	case messages.RunspacePoolStateBroken:
		return true, fmt.Errorf("server reported broken state")
	default:
		return true, fmt.Errorf("%w: invalid pool state %d", ErrProtocolViolation, stateInfo.State)
	}
	return false, nil
}

// Fail marks this pool broken and fails its active pipelines and pending
// operations. The transport owner remains responsible for remote cleanup.
// Repeated calls preserve the first terminal transition and its cause.
func (p *Pool) Fail(err error) {
	if err == nil {
		err = ErrBroken
	}
	p.cleanup(StateBroken, err)
}

// Only the owner of a protocol failure attempts remote teardown. A concurrent
// explicit close remains responsible for its own transport acknowledgment.
func (p *Pool) failProtocol(dispatch context.Context, cause error) {
	p.mu.RLock()
	transport := p.transport
	p.mu.RUnlock()
	if !p.finishCleanup(dispatch, StateBroken, cause, true) {
		return
	}
	if closer, ok := transport.(interface {
		CloseRunspace(context.Context, uuid.UUID) error
	}); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(p.ctx), 30*time.Second)
		defer cancel()
		if err := closer.CloseRunspace(ctx, p.id); err != nil {
			p.logWarn("Failed to close pool after protocol error (%T)", err)
		}
	}
}

// cleanup detaches active pipelines and publishes the terminal state before
// canceling work or invoking user callbacks.
func (p *Pool) cleanup(endState State, err error) {
	p.finishCleanup(context.Background(), endState, err, false)
}

// A dispatcher read ending during an explicit close leaves the terminal
// transition to CloseRunspace, which observes the matching acknowledgment or
// the transport's read error. Check cancellation under the same lock as
// Disconnect so a late reader or callback cannot terminate a reattached pool.
func (p *Pool) finishCleanup(ctx context.Context, endState State, err error, preserveClosing bool) bool {
	p.mu.Lock()
	if p.terminated || ctx.Err() != nil || (preserveClosing && p.clientClosing) {
		p.mu.Unlock()
		return false
	}
	p.terminated = true
	p.closeUserEventsLocked()
	p.cleanupError = err
	p.setState(endState)
	cb := p.securityCallback
	var active []*pipeline.Pipeline
	p.pipelines.Range(func(id, value any) bool {
		p.pipelines.Delete(id)
		active = append(active, value.(*pipeline.Pipeline))
		return true
	})
	p.mu.Unlock()

	p.sessionCrypto.close()
	for _, pl := range active {
		if err != nil {
			pl.Fail(fmt.Errorf("runspace pool terminated: %w", err))
		} else {
			pl.Cancel()
		}
	}
	p.cancel()
	close(p.doneCh)
	if endState == StateBroken || err != nil {
		notifySessionLifecycle(cb, "failed", "failure", nil)
	} else {
		notifySessionLifecycle(cb, "closed", "success", nil)
	}
	return true
}

// GetHandshakeFragments generates the base64-encoded PSRP fragments matching
// the session initialization messages (SESSION_CAPABILITY and INIT_RUNSPACEPOOL).
// This is used for creating the creationXml for the WSMan shell creation.
func (p *Pool) GetHandshakeFragments() ([]byte, error) {
	p.mu.RLock()
	minRunspaces := p.minRunspaces
	maxRunspaces := p.maxRunspaces
	p.mu.RUnlock()

	// 1. Session Capability
	capMsg := p.createSessionCapabilityMessage()
	capFrags, err := p.prepareMessage(capMsg)
	if err != nil {
		return nil, fmt.Errorf("prepare capability fragments: %w", err)
	}

	// 2. Init RunspacePool
	initMsg, err := p.createInitRunspacePoolMessage(minRunspaces, maxRunspaces)
	if err != nil {
		return nil, err
	}
	initFrags, err := p.prepareMessage(initMsg)
	if err != nil {
		return nil, fmt.Errorf("prepare init fragments: %w", err)
	}

	// Flatten all fragments into a single byte slice by encoding each
	var result []byte
	for _, f := range capFrags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode capability fragment: %w", err)
		}
		result = append(result, encoded...)
	}
	for _, f := range initFrags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode init fragment: %w", err)
		}
		result = append(result, encoded...)
	}

	return result, nil
}

// GetConnectHandshakeFragments generates the PSRP fragments for connecting to
// an existing disconnected RunspacePool (SESSION_CAPABILITY + CONNECT_RUNSPACEPOOL).
// This is used for the connectXml in WSManConnectShellEx when a NEW client
// connects to a session that was disconnected by a different client.
func (p *Pool) GetConnectHandshakeFragments() ([]byte, error) {
	p.mu.Lock()
	if p.state != StateBeforeOpen {
		p.mu.Unlock()
		return nil, ErrAlreadyOpen
	}
	p.setState(StateConnecting)
	p.mu.Unlock()

	// 1. Session Capability
	capMsg := p.createSessionCapabilityMessage()
	capFrags, err := p.prepareMessage(capMsg)
	if err != nil {
		return nil, fmt.Errorf("prepare capability fragments: %w", err)
	}

	// 2. Connect RunspacePool
	connectMsg := p.createConnectRunspacePoolMessage()
	connectFrags, err := p.prepareMessage(connectMsg)
	if err != nil {
		return nil, fmt.Errorf("prepare connect fragments: %w", err)
	}

	// Flatten all fragments into a single byte slice
	var result []byte
	for _, f := range capFrags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode capability fragment: %w", err)
		}
		result = append(result, encoded...)
	}
	for _, f := range connectFrags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode connect fragment: %w", err)
		}
		result = append(result, encoded...)
	}

	return result, nil
}

// receiveMessage receives and reassembles a PSRP message from the transport.
func (p *Pool) receiveMessage(ctx context.Context) (*messages.Message, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	p.mu.RLock()
	transport, assembler := p.transport, p.assembler
	p.mu.RUnlock()
	if _, ok := transport.(contextualReader); !ok {
		if conn, ok := transport.(interface{ SetReadDeadline(time.Time) error }); ok && ctx.Done() != nil {
			defer interruptOnCancel(ctx, conn.SetReadDeadline)()
		}
	}
	return readMessage(contextReader{ctx: ctx, reader: transport}, assembler)
}

func interruptOnCancel(ctx context.Context, setDeadline func(time.Time) error) func() {
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		// Transports with an unsupported deadline still require their owner to
		// unblock the operation. A borrowed stream remains open.
		_ = setDeadline(time.Now())
		close(interrupted)
	})
	return func() {
		if !stop() {
			<-interrupted
			_ = setDeadline(time.Time{})
		}
	}
}

type contextualReader interface {
	ReadContext(context.Context, []byte) (int, error)
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if reader, ok := r.reader.(contextualReader); ok {
		return reader.ReadContext(r.ctx, data)
	}
	n, err := r.reader.Read(data)
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return n, ctxErr
	}
	return n, err
}

func readMessage(reader io.Reader, assembler *fragments.Assembler) (*messages.Message, error) {
	for {
		frag, err := fragments.Read(reader)
		if err != nil {
			if errors.Is(err, io.EOF) && assembler.Pending() > 0 {
				return nil, errors.Join(io.ErrUnexpectedEOF, fragments.ErrIncompleteMessage)
			}
			return nil, err
		}
		complete, msgData, err := assembler.Add(frag)
		frag.Release()
		if err != nil {
			return nil, fmt.Errorf("assemble fragment: %w", err)
		}
		if complete {
			// Add owns the reassembled bytes independently of the released
			// fragment. The message can retain them without another copy.
			msg, err := messages.DecodeView(msgData)
			if err != nil {
				return nil, fmt.Errorf("decode message: %w", err)
			}
			return msg, nil
		}
	}
}

// ReceiveMessageWithHostCallbacks receives a message and automatically handles host callbacks.
// If a RUNSPACEPOOL_HOST_CALL message is received, it processes the callback and continues
// receiving until a non-host-call message is received.
//
// This is useful during Open() and other operations where host callbacks may occur.
func (p *Pool) receiveMessageWithHostCallbacks(ctx context.Context) (*messages.Message, error) {
	for {
		msg, err := p.receiveMessage(ctx)
		if err != nil {
			return nil, err
		}

		if err := p.validateIncomingIdentity(msg); err != nil {
			return nil, err
		}
		switch msg.Type {
		case messages.MessageTypeRunspaceHostCall:
			result := make(chan error, 1)
			if err := p.enqueueHostCall(hostCallJob{
				ctx: ctx, msg: msg, complete: func(err error) { result <- err },
			}); err != nil {
				return nil, err
			}
			select {
			case err := <-result:
				if err != nil {
					return nil, fmt.Errorf("handle host call: %w", err)
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return msg, nil
		}

	}
}

// capabilityData represents parsed SESSION_CAPABILITY data.
type capabilityData struct {
	ProtocolVersion      string
	PSVersion            string
	SerializationVersion string
}

func psProperty[T any](obj *serialization.PSObject, name string) (T, bool) {
	value, _ := obj.Get(name)
	result, ok := value.(T)
	return result, ok
}

// parseCapabilityData parses the CLIXML capability data from a SESSION_CAPABILITY message.
func parseCapabilityData(data []byte) (*capabilityData, error) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	objs, err := deser.Deserialize(data)
	if err != nil {
		return nil, fmt.Errorf("deserialize capability data: %w", err)
	}

	if len(objs) == 0 {
		return nil, fmt.Errorf("no capability object in message")
	}

	// The capability should be a PSObject with properties
	psObj, ok := objs[0].(*serialization.PSObject)
	if !ok {
		return nil, fmt.Errorf("capability is not a PSObject, got %T", objs[0])
	}

	caps := &capabilityData{}

	// Extract protocol version
	if pv, ok := psProperty[string](psObj, "protocolversion"); ok {
		caps.ProtocolVersion = pv
	}

	// Extract PS version
	if psv, ok := psProperty[string](psObj, "PSVersion"); ok {
		caps.PSVersion = psv
	}

	// Extract serialization version
	if sv, ok := psProperty[string](psObj, "SerializationVersion"); ok {
		caps.SerializationVersion = sv
	}

	return caps, nil
}

// runspacePoolStateInfo represents parsed RUNSPACEPOOL_STATE data.
type runspacePoolStateInfo struct {
	State        messages.RunspacePoolState
	MinRunspaces int
	MaxRunspaces int
}

// parseRunspacePoolState parses the CLIXML state data from a RUNSPACEPOOL_STATE message.
func parseRunspacePoolState(data []byte) (*runspacePoolStateInfo, error) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	objs, err := deser.Deserialize(data)
	if err != nil {
		return nil, fmt.Errorf("deserialize state data: %w", err)
	}

	if len(objs) == 0 {
		return nil, fmt.Errorf("no state object in message")
	}

	info := &runspacePoolStateInfo{}

	// The state can be either a raw Int32 or a PSObject with RunspaceState property
	switch v := objs[0].(type) {
	case int32:
		info.State = messages.RunspacePoolState(v)
	case *serialization.PSObject:
		state, ok := psProperty[int32](v, "RunspaceState")
		if !ok {
			state, ok = psProperty[int32](v, "RunspacePoolState")
		}
		if !ok {
			return nil, errors.New("missing runspace pool state")
		}
		info.State = messages.RunspacePoolState(state)
		// Also check for min/max runspaces in the same object
		if minRS, ok := psProperty[int32](v, "MinRunspaces"); ok {
			info.MinRunspaces = int(minRS)
		}
		if maxRS, ok := psProperty[int32](v, "MaxRunspaces"); ok {
			info.MaxRunspaces = int(maxRS)
		}
	default:
		return nil, fmt.Errorf("state is not int32 or PSObject, got %T", objs[0])
	}

	// Additional objects may contain min/max runspaces
	if len(objs) > 1 {
		if psObj, ok := objs[1].(*serialization.PSObject); ok {
			if minRS, ok := psProperty[int32](psObj, "MinRunspaces"); ok {
				info.MinRunspaces = int(minRS)
			}
			if maxRS, ok := psProperty[int32](psObj, "MaxRunspaces"); ok {
				info.MaxRunspaces = int(maxRS)
			}
		}
	}

	return info, nil
}

func parseRunspaceAvailability(data []byte) (availabilityReply, error) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	objs, err := deser.Deserialize(data)
	if err != nil {
		return availabilityReply{}, fmt.Errorf("deserialize availability: %w", err)
	}

	if len(objs) == 0 {
		return availabilityReply{}, errors.New("empty availability response")
	}

	value := objs[0]
	if obj, ok := value.(*serialization.PSObject); ok {
		if v, present := obj.Get("SetMinMaxRunspacesResponse"); present {
			id, ok := psProperty[int64](obj, "ci")
			if !ok || id <= 0 {
				return availabilityReply{}, errors.New("invalid availability call ID")
			}
			if accepted, ok := v.(bool); ok {
				return availabilityReply{id: id, control: true, accepted: accepted}, nil
			}
			count, valid := availabilityCount(v)
			if !valid {
				return availabilityReply{}, fmt.Errorf("invalid availability count of type %T", v)
			}
			return availabilityReply{id: id, count: count}, nil
		}
		// Legacy counts can still update the cache without acknowledging a probe.
		value = obj.Value
		for _, name := range []string{"Count", "Availability"} {
			prop, _ := obj.Get(name)
			if count, ok := availabilityCount(prop); ok {
				return availabilityReply{count: count}, nil
			}
		}
	}
	if count, ok := availabilityCount(value); ok {
		return availabilityReply{count: count}, nil
	}
	return availabilityReply{}, fmt.Errorf("unexpected type for availability: %T", value)
}

func availabilityCount(value any) (int, bool) {
	switch count := value.(type) {
	case int64:
		if count >= 0 && count <= int64(math.MaxInt) {
			return int(count), true
		}
	case int32:
		return int(count), count >= 0
	case int:
		return count, count >= 0
	}
	return 0, false
}

// logf logs a debug message if a logger is configured.
//
//nolint:unparam // v is intentionally variadic for future use
func (p *Pool) logf(format string, v ...interface{}) {
	p.mu.RLock()
	logger := p.logger
	slogger := p.slogLogger
	p.mu.RUnlock()

	if slogger != nil {
		slogger.Debug(fmt.Sprintf(format, v...))
	} else if logger != nil {
		logger.Printf(format, v...)
	}
}

// logWarn logs a warning message (potential issues, recoverable).
func (p *Pool) logWarn(format string, v ...interface{}) {
	p.mu.RLock()
	slogger := p.slogLogger
	p.mu.RUnlock()

	if slogger != nil {
		slogger.Warn(fmt.Sprintf(format, v...))
	}
}

// logError logs an error message (failures that affect function).
func (p *Pool) logError(format string, v ...interface{}) {
	p.mu.RLock()
	slogger := p.slogLogger
	p.mu.RUnlock()

	if slogger != nil {
		slogger.Error(fmt.Sprintf(format, v...))
	}
}

// isTimeoutError checks if the error is a network timeout.
func isTimeoutError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
