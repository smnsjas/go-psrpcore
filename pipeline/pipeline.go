package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/internal/psrpversion"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

var (
	// ErrInvalidState is returned when an operation is attempted in an invalid state.
	ErrInvalidState = errors.New("invalid pipeline state")
	// ErrBufferFull is returned when a channel buffer is full and a message cannot be delivered within the timeout.
	ErrBufferFull = errors.New("channel buffer full, message delivery timed out")
)

const (
	// DefaultChannelCapacity is the number of queued records per stream.
	DefaultChannelCapacity = 100
	// MaxChannelCapacity bounds the seven channel allocations per pipeline.
	MaxChannelCapacity = 1 << 16

	// DefaultChannelTimeout is the default timeout for channel send operations when buffer is full.
	// This provides back-pressure to prevent unbounded memory growth while avoiding deadlocks.
	DefaultChannelTimeout = 5 * time.Second
)

// State represents the current state of a Pipeline.
type State int

const (
	// StateNotStarted indicates the pipeline has not been invoked yet.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 0.
	StateNotStarted State = iota
	// StateRunning indicates the pipeline is currently executing.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 1.
	StateRunning
	// StateStopping indicates the pipeline is in the process of stopping.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 2.
	StateStopping
	// StateStopped indicates the pipeline has been stopped.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 3.
	StateStopped
	// StateCompleted indicates the pipeline completed successfully.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 4.
	StateCompleted
	// StateFailed indicates the pipeline failed with an error.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 5.
	StateFailed
	// StateDisconnected indicates the pipeline is in disconnected state.
	// MS-PSRP Section 2.2.3.5: PSInvocationState value 6.
	StateDisconnected
)

// String returns a string representation of the state.
func (s State) String() string {
	switch s {
	case StateNotStarted:
		return "NotStarted"
	case StateRunning:
		return "Running"
	case StateStopping:
		return "Stopping"
	case StateStopped:
		return "Stopped"
	case StateCompleted:
		return "Completed"
	case StateFailed:
		return "Failed"
	case StateDisconnected:
		return "Disconnected"
	default:
		return fmt.Sprintf("Unknown(%d)", s)
	}
}

// Transport defines the interface for sending messages to the server.
// This is typically implemented by the RunspacePool. A transport can also
// implement PipelineChannelCapacity() int to select the capacity of each
// stream at construction. Values outside 1..MaxChannelCapacity use the default.
type Transport interface {
	SendMessage(ctx context.Context, msg *messages.Message) error
	SendMessages(ctx context.Context, msgs []*messages.Message) error
	Host() host.Host
}

// Pipeline represents a PSRP command execution pipeline.
type Pipeline struct {
	mu       sync.RWMutex
	streamMu sync.RWMutex

	id         uuid.UUID
	runspaceID uuid.UUID
	state      State
	transport  Transport

	// powerShell represents the pipeline definition (commands and parameters)
	powerShell *objects.PowerShell

	// Channels for streams
	outputCh      chan *messages.Message
	errorCh       chan *messages.Message
	warningCh     chan *messages.Message
	verboseCh     chan *messages.Message
	debugCh       chan *messages.Message
	progressCh    chan *messages.Message
	informationCh chan *messages.Message

	// Completion
	doneCh          chan struct{}
	err             error
	completionHooks []func()
	remoteDone      bool
	signalPending   bool

	// Debug logging
	slogLogger *slog.Logger
	// Lifecycle management
	ctx    context.Context
	cancel context.CancelFunc

	// channelTimeout is the timeout (in nanoseconds) for channel send operations when buffer is full.
	// Accessed via atomic operations.
	channelTimeout atomic.Int64

	// skipInvokeSend prevents Invoke from sending the CreatePipeline message.
	// Used when the data was already sent via another mechanism (e.g., WSMan Command Arguments).
	skipInvokeSend bool
}

// SetSlogLogger sets the structured logger for debug logging.
func (p *Pipeline) SetSlogLogger(logger *slog.Logger) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slogLogger = logger.With("component", "pipeline", "pipeline_id", p.id, "runspace_id", p.runspaceID)
}

// logInfo logs an informational message (normal operations).
func (p *Pipeline) logInfo(format string, v ...interface{}) {
	p.mu.RLock()
	logger := p.slogLogger
	p.mu.RUnlock()

	if logger != nil {
		logger.Info(fmt.Sprintf(format, v...))
	}
}

// NewWithContext creates a new Pipeline with the given context.
// The context is used for cancellation propagation.
func NewWithContext(
	ctx context.Context,
	transport Transport,
	runspaceID uuid.UUID,
	command string,
) *Pipeline {
	ps := objects.NewPowerShell()
	// Default to true (script) to support arbitrary commands and pipelines
	ps.AddCommand(command, true)

	return newPipeline(ctx, transport, runspaceID, uuid.New(), StateNotStarted, ps)
}

func newPipeline(
	ctx context.Context, transport Transport, runspaceID, id uuid.UUID, state State, ps *objects.PowerShell,
) *Pipeline {
	capacity := DefaultChannelCapacity
	if source, ok := transport.(interface{ PipelineChannelCapacity() int }); ok {
		if n := source.PipelineChannelCapacity(); n > 0 && n <= MaxChannelCapacity {
			capacity = n
		}
	}
	pipelineCtx, cancel := context.WithCancel(ctx)
	p := &Pipeline{
		id:            id,
		runspaceID:    runspaceID,
		state:         state,
		transport:     transport,
		powerShell:    ps,
		outputCh:      make(chan *messages.Message, capacity),
		errorCh:       make(chan *messages.Message, capacity),
		warningCh:     make(chan *messages.Message, capacity),
		verboseCh:     make(chan *messages.Message, capacity),
		debugCh:       make(chan *messages.Message, capacity),
		progressCh:    make(chan *messages.Message, capacity),
		informationCh: make(chan *messages.Message, capacity),
		doneCh:        make(chan struct{}),
		ctx:           pipelineCtx,
		cancel:        cancel,
	}
	p.channelTimeout.Store(int64(DefaultChannelTimeout))
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, func() { p.Fail(context.Cause(ctx)) })
		p.OnDone(func() { stop() })
	}
	return p
}

// New creates a new Pipeline attached to the given transport.
// command can be a raw script, which will be wrapped in a PowerShell object.
// For better lifecycle control, consider using NewWithContext instead.
func New(transport Transport, runspaceID uuid.UUID, command string) *Pipeline {
	return NewWithContext(context.Background(), transport, runspaceID, command)
}

// NewWithID creates a new Pipeline with a specific ID attached to the given transport.
// This is used for recovering disconnected pipelines.
func NewWithID(transport Transport, runspaceID, pipelineID uuid.UUID) *Pipeline {
	return newPipeline(context.Background(), transport, runspaceID, pipelineID, StateRunning, objects.NewPowerShell())
}

// NewBuilder creates a new Pipeline with an empty command list.
// Use AddCommand/AddParameter to build the pipeline.
func NewBuilder(transport Transport, runspaceID uuid.UUID) *Pipeline {
	return newPipeline(context.Background(), transport, runspaceID, uuid.New(), StateNotStarted, objects.NewPowerShell())
}

// SkipInvokeSend prevents Invoke from sending the CreatePipeline message.
// Use this when the CreatePipeline data was already sent via another mechanism
// (e.g., embedded in WSMan Command Arguments).
func (p *Pipeline) SkipInvokeSend() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.skipInvokeSend = true
}

// CreateMessage serializes the command definition for an external transport.
func (p *Pipeline) CreateMessage() (*messages.Message, error) {
	serializer := serialization.NewSerializerWithEncryption(p.EncryptionProvider())
	defer serializer.Close()

	p.mu.RLock()
	// The default pipeline inherits the host already sent in INIT_RUNSPACEPOOL.
	cmdData, err := serializer.SerializeRaw(p.powerShell)
	p.mu.RUnlock()
	if err != nil {
		return nil, fmt.Errorf("serialize command: %w", err)
	}
	return messages.NewCreatePipeline(p.runspaceID, p.id, cmdData), nil
}

// GetCreatePipelineData generates standalone CREATE_PIPELINE fragment bytes.
// Use the pool's allocator when the command is part of a runspace pool.
func (p *Pipeline) GetCreatePipelineData() ([]byte, error) {
	return p.GetCreatePipelineDataWithID(1)
}

// GetCreatePipelineDataWithID generates standalone CREATE_PIPELINE fragment
// bytes using objectID. Use the pool's allocator for pool-wide uniqueness.
func (p *Pipeline) GetCreatePipelineDataWithID(objectID uint64) ([]byte, error) {
	msg, err := p.CreateMessage()
	if err != nil {
		return nil, err
	}
	encoded, err := msg.Encode()
	if err != nil {
		return nil, fmt.Errorf("encode message: %w", err)
	}
	fragmenter := fragments.NewFragmenterWithID(fragments.HeaderSize+fragments.MaxBlobSize, objectID-1)
	frags, err := fragmenter.Fragment(encoded)
	if err != nil {
		return nil, fmt.Errorf("fragment message: %w", err)
	}
	var result []byte
	for _, f := range frags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode fragment: %w", err)
		}
		result = append(result, encoded...)
	}
	return result, nil
}

// GetCloseInputData generates the PSRP fragments for the END_OF_PIPELINE_INPUT message.
// This allows embedding the EOF message in the WSMan Command arguments.
func (p *Pipeline) GetCloseInputData() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	msg := messages.NewEndOfPipelineInput(p.runspaceID, p.id)

	encoded, err := msg.Encode()
	if err != nil {
		return nil, fmt.Errorf("encode message: %w", err)
	}

	fragmenter := fragments.NewFragmenter(32768)
	frags, err := fragmenter.Fragment(encoded)
	if err != nil {
		return nil, fmt.Errorf("fragment message: %w", err)
	}

	var result []byte
	for _, f := range frags {
		encoded, err := f.Encode()
		if err != nil {
			return nil, fmt.Errorf("encode fragment: %w", err)
		}
		result = append(result, encoded...)
	}

	return result, nil
}

// AddCommand adds a cmdlet or script to the pipeline.
// isScript should be true if name is a script block or raw script code.
func (p *Pipeline) AddCommand(name string, isScript bool) *Pipeline {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.powerShell.AddCommand(name, isScript)
	return p
}

// AddParameter adds a named parameter to the last added command.
func (p *Pipeline) AddParameter(name string, value interface{}) *Pipeline {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.powerShell.AddParameter(name, value)
	return p
}

// AddArgument adds a positional argument (unnamed parameter) to the last added command.
func (p *Pipeline) AddArgument(value interface{}) *Pipeline {
	// Positional arguments are just parameters with empty names in some contexts,
	// but strictly speaking PSRP often treats them as parameters with no name in the list.
	// We'll reuse AddParameter with empty name which is common convention or check implementation details.
	// For now, empty string name implies positional.
	return p.AddParameter("", value)
}

// SetNoInput controls whether the server should expect pipeline input.
func (p *Pipeline) SetNoInput(noInput bool) *Pipeline {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.powerShell.NoInput = noInput
	return p
}

// SetChannelTimeout sets the timeout for channel send operations when buffers are full.
// The default is DefaultChannelTimeout (5 seconds).
// Setting a longer timeout allows for slower consumers, while a shorter timeout provides faster failure detection.
func (p *Pipeline) SetChannelTimeout(timeout time.Duration) *Pipeline {
	p.channelTimeout.Store(int64(timeout))
	return p
}

// ID returns the unique identifier of the pipeline.
func (p *Pipeline) ID() uuid.UUID {
	return p.id
}

// State returns the current state of the pipeline.
func (p *Pipeline) State() State {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}

// NeedsRemoteStop reports a local failure for which the transport should
// stop the remote command before releasing it. A pending signal owns that
// stop. An acknowledged stop or server terminal state needs no more signals.
func (p *Pipeline) NeedsRemoteStop() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state == StateFailed && !p.remoteDone && !p.signalPending
}

// Cancel cancels the pipeline execution locally.
// This does not send a stop signal to the server.
func (p *Pipeline) Cancel() {
	p.Fail(context.Canceled)
}

// Disconnect ends local processing after the pool detaches. Wait reports
// context.Canceled and the remote command remains available for reconnection.
func (p *Pipeline) Disconnect() {
	p.transition(StateDisconnected, context.Canceled, false)
}

// Context is canceled when the pipeline reaches a terminal state.
func (p *Pipeline) Context() context.Context { return p.ctx }

// OnDone registers a callback that runs during terminal cleanup, before Wait
// returns. If the pipeline is already terminal, fn is called immediately.
// The callback must return promptly and must not wait on Done.
func (p *Pipeline) OnDone(fn func()) {
	p.mu.Lock()
	if !isTerminal(p.state) {
		p.completionHooks = append(p.completionHooks, fn)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	fn()
}

// Invoke starts the pipeline execution.
func (p *Pipeline) Invoke(ctx context.Context) error {
	p.logInfo("Invoke called")
	p.mu.Lock()
	if p.state != StateNotStarted {
		p.mu.Unlock()
		return ErrInvalidState
	}
	p.state = StateRunning
	skipSend := p.skipInvokeSend
	p.mu.Unlock()

	// If CreatePipeline data was already sent (e.g., via WSMan Command Arguments),
	// skip sending it again
	if skipSend {
		return nil
	}

	msg, err := p.CreateMessage()
	if err == nil {
		err = p.sendMessage(ctx, msg)
	}
	if err != nil {
		err = fmt.Errorf("start pipeline: %w", err)
		p.Fail(err)
		return err
	}

	return nil
}

// Stop signals the running pipeline through its transport. A successful
// acknowledgment transitions it to Stopped. A failed signal fails the pipeline.
func (p *Pipeline) Stop(ctx context.Context) error {
	p.logInfo("Stop called")
	if err := p.beginStop(nil); err != nil {
		return err
	}
	return p.signalStop(ctx, StateStopped)
}

func (p *Pipeline) beginStop(reason error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateRunning {
		return fmt.Errorf("%w: cannot stop pipeline that is not running (state=%s)", ErrInvalidState, p.state)
	}
	p.state = StateStopping
	p.signalPending = true
	p.err = reason
	return nil
}

// Keep the dispatcher free to process other commands while the transport
// acknowledges a protocol stop. Wait retains the original processing error.
func (p *Pipeline) stopForError(reason error, terminal State) {
	if p.beginStop(reason) != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
		defer cancel()
		// signalStop reports transport errors through Wait.
		_ = p.signalStop(ctx, terminal)
	}()
}

func (p *Pipeline) signalStop(ctx context.Context, terminal State) error {
	transport, ok := p.transport.(interface {
		SignalPipeline(context.Context, uuid.UUID) error
	})
	var err error
	if ok {
		signalCtx, cancel := p.operationContext(ctx)
		defer cancel()
		err = transport.SignalPipeline(signalCtx, p.id)
		if errors.Is(err, context.Canceled) && ctx.Err() == nil && p.State() == StateStopped {
			return nil
		}
	} else {
		err = errors.ErrUnsupported
	}
	if err != nil {
		p.mu.Lock()
		p.signalPending = false
		p.mu.Unlock()
		err = fmt.Errorf("signal pipeline: %w", err)
		p.Fail(err)
		return err
	}
	p.transition(terminal, nil, true)
	return nil
}

// SendInput sends data to the running pipeline's input stream.
// It serializes the data to CLIXML and sends a PIPELINE_INPUT message (MS-PSRP 2.2.2.17).
func (p *Pipeline) SendInput(ctx context.Context, data interface{}) error {
	p.mu.Lock()
	if p.state != StateRunning {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot send input to pipeline that is not running (state=%s)", ErrInvalidState, state)
	}
	p.mu.Unlock()

	serializer := serialization.NewSerializerWithEncryption(p.EncryptionProvider())
	defer serializer.Close()
	// A transport may retain the message beyond this call.
	xmlData, err := serializer.SerializeRaw(data)
	if err != nil {
		return fmt.Errorf("serialize input: %w", err)
	}

	msg := messages.NewPipelineInput(p.runspaceID, p.id, xmlData)
	if err := p.sendMessage(ctx, msg); err != nil {
		return fmt.Errorf("send pipeline input: %w", err)
	}

	return nil
}

// SendInputBatch sends multiple input items to the running pipeline in a
// single transport operation. Each item becomes a separate PIPELINE_INPUT
// message per MS-PSRP 2.2.2.17, but all messages are batched into one
// HTTP round trip via multiple <rsp:Stream> elements in the WSMan Send body.
func (p *Pipeline) SendInputBatch(ctx context.Context, items []interface{}) error {
	if len(items) == 0 {
		return nil
	}

	// Fast path: single item delegates to SendInput
	if len(items) == 1 {
		return p.SendInput(ctx, items[0])
	}

	p.mu.Lock()
	if p.state != StateRunning {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot send input to pipeline that is not running (state=%s)", ErrInvalidState, state)
	}
	p.mu.Unlock()

	// Serialize each item individually into its own PIPELINE_INPUT message
	msgs := make([]*messages.Message, 0, len(items))
	for _, item := range items {
		serializer := serialization.NewSerializerWithEncryption(p.EncryptionProvider())
		xmlData, err := serializer.SerializeRaw(item)
		serializer.Close()
		if err != nil {
			return fmt.Errorf("serialize input: %w", err)
		}

		msgs = append(msgs, messages.NewPipelineInput(p.runspaceID, p.id, xmlData))
	}

	sendCtx, cancel := p.operationContext(ctx)
	defer cancel()
	if err := p.transport.SendMessages(sendCtx, msgs); err != nil {
		return fmt.Errorf("send pipeline input batch: %w", err)
	}

	return nil
}

// CloseInput closes the pipeline's input stream.
// It sends an END_OF_PIPELINE_INPUT message (MS-PSRP 2.2.2.18).
func (p *Pipeline) CloseInput(ctx context.Context) error {
	p.mu.Lock()
	if p.state != StateRunning {
		state := p.state
		p.mu.Unlock()
		return fmt.Errorf("%w: cannot close input of pipeline that is not running (state=%s)", ErrInvalidState, state)
	}
	p.mu.Unlock()

	// Send END_OF_PIPELINE_INPUT message (MS-PSRP 2.2.2.18)
	msg := messages.NewEndOfPipelineInput(p.runspaceID, p.id)
	if err := p.sendMessage(ctx, msg); err != nil {
		return fmt.Errorf("send end of pipeline input: %w", err)
	}

	return nil
}

// Output returns a channel that emits output messages.
func (p *Pipeline) Output() <-chan *messages.Message {
	return p.outputCh
}

// Error returns a channel that emits error messages.
func (p *Pipeline) Error() <-chan *messages.Message {
	return p.errorCh
}

// Warning returns a channel that emits warning messages.
func (p *Pipeline) Warning() <-chan *messages.Message {
	return p.warningCh
}

// Verbose returns a channel that emits verbose messages.
func (p *Pipeline) Verbose() <-chan *messages.Message {
	return p.verboseCh
}

// Debug returns a channel that emits debug messages.
func (p *Pipeline) Debug() <-chan *messages.Message {
	return p.debugCh
}

// Progress returns a channel that emits progress messages.
func (p *Pipeline) Progress() <-chan *messages.Message {
	return p.progressCh
}

// Information returns a channel that emits information messages.
func (p *Pipeline) Information() <-chan *messages.Message {
	return p.informationCh
}

// Wait waits for the pipeline to complete and returns any error.
func (p *Pipeline) Wait() error {
	<-p.doneCh
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.err
}

// Done returns a channel that is closed when the pipeline completes.
// This can be used with select for non-blocking completion checks.
func (p *Pipeline) Done() <-chan struct{} {
	return p.doneCh
}

func (p *Pipeline) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	sendCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	if p.ctx.Err() != nil {
		cancel()
	}
	return sendCtx, func() {
		stop()
		cancel()
	}
}

func (p *Pipeline) sendMessage(ctx context.Context, msg *messages.Message) error {
	sendCtx, cancel := p.operationContext(ctx)
	defer cancel()
	return p.transport.SendMessage(sendCtx, msg)
}

// sendToChannel sends a message to the specified channel with timeout-based back-pressure.
func (p *Pipeline) sendToChannel(
	ch chan *messages.Message,
	msg *messages.Message,
	name string,
) error {
	p.streamMu.RLock()
	defer p.streamMu.RUnlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}

	// Try immediate send first (fast path)
	select {
	case ch <- msg:
		return nil
	default:
	}

	// Buffer full - block with timeout for back-pressure
	timeout := time.Duration(p.channelTimeout.Load())

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case ch <- msg:
		return nil
	case <-timer.C:
		return fmt.Errorf("%w: %s channel timeout after %v", ErrBufferFull, name, timeout)
	case <-p.ctx.Done():
		return p.ctx.Err()
	}
}

// HandleMessage processes an incoming message destined for this pipeline.
// Messages are delivered to buffered channels with timeout-based back-pressure.
// If a channel buffer is full, this method will block for up to channelTimeout
// before returning ErrBufferFull. This prevents unbounded memory growth while
// avoiding deadlocks with slow consumers.
func (p *Pipeline) HandleMessage(msg *messages.Message) error {
	state := p.State()
	if state == StateNotStarted {
		return ErrInvalidState
	}
	// While a stop is pending, only the final state can still affect the
	// pipeline. Output accepted before the stop remains buffered.
	if state == StateStopping && msg.Type != messages.MessageTypePipelineState {
		return nil
	}
	switch msg.Type {
	case messages.MessageTypePipelineOutput:
		return p.sendToChannel(p.outputCh, msg, "output")

	case messages.MessageTypeErrorRecord:
		return p.sendToChannel(p.errorCh, msg, "error")

	case messages.MessageTypeWarningRecord:
		return p.sendToChannel(p.warningCh, msg, "warning")

	case messages.MessageTypeVerboseRecord:
		return p.sendToChannel(p.verboseCh, msg, "verbose")

	case messages.MessageTypeDebugRecord:
		return p.sendToChannel(p.debugCh, msg, "debug")

	case messages.MessageTypeProgressRecord:
		return p.sendToChannel(p.progressCh, msg, "progress")

	case messages.MessageTypeInformationRecord:
		return p.receiveInformation(msg)

	case messages.MessageTypePipelineState:
		p.handleState(msg.Data)
	case messages.MessageTypePipelineHostCall:
		if err := p.receiveHostCall(msg); err != nil {
			p.stopForError(fmt.Errorf("handle host call: %w", err), StateFailed)
		}
	default:
		p.stopForError(fmt.Errorf("unexpected pipeline message %#x", msg.Type), StateStopped)
	}
	return nil
}

func (p *Pipeline) receiveInformation(msg *messages.Message) error {
	if source, ok := p.transport.(interface{ ServerProtocolVersion() string }); ok {
		// INFORMATION_RECORD was introduced with PSRP 2.3. Transports
		// resuming an existing session may have no negotiated version.
		version := source.ServerProtocolVersion()
		if version != "" && !psrpversion.Supports23(version) {
			p.stopForError(fmt.Errorf("INFORMATION_RECORD unsupported by PSRP %s", version), StateFailed)
			return nil
		}
	}
	return p.sendToChannel(p.informationCh, msg, "information")
}

func (p *Pipeline) receiveHostCall(msg *messages.Message) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if transport, ok := p.transport.(interface {
		QueuePipelineHostCall(context.Context, *messages.Message, func() bool, func(error)) error
	}); ok {
		completedNormally := func() bool { return p.State() == StateCompleted }
		return transport.QueuePipelineHostCall(p.ctx, msg, completedNormally, func(err error) {
			if err != nil && p.ctx.Err() == nil {
				p.stopForError(fmt.Errorf("handle host call: %w", err), StateFailed)
			}
		})
	}
	return p.handleHostCall(p.ctx, msg)
}

func (p *Pipeline) handleState(data []byte) {
	deser := serialization.NewDeserializer()
	defer deser.Close()
	objs, err := deser.Deserialize(data)
	if err != nil {
		p.stopForError(fmt.Errorf("parse pipeline state: %w", err), StateFailed)
		return
	}
	if len(objs) != 1 {
		p.stopForError(fmt.Errorf("parse pipeline state: expected one CLIXML object, got %d", len(objs)), StateFailed)
		return
	}

	// MS-PSRP 2.2.2.21 wraps the state in a PipelineState property.
	var stateVal int32
	var exception interface{}

	switch v := objs[0].(type) {
	case int32:
		// Accept the bare value from legacy callers on input only.
		stateVal = v
	case *serialization.PSObject:
		value, _ := v.Get("PipelineState")
		var ok bool
		stateVal, ok = value.(int32)
		if !ok {
			p.stopForError(errors.New("parse pipeline state: missing PipelineState"), StateFailed)
			return
		}
		exception, _ = v.Get("ExceptionAsErrorRecord")

	default:
		p.stopForError(fmt.Errorf("parse pipeline state: unexpected CLIXML type %T", v), StateFailed)
		return
	}

	switch messages.PipelineState(stateVal) {
	case messages.PipelineStateNotStarted:
		p.transition(StateNotStarted, nil, true)
	case messages.PipelineStateRunning:
		p.transition(StateRunning, nil, true)
	case messages.PipelineStateStopping:
		p.transition(StateStopping, nil, true)
	case messages.PipelineStateStopped:
		p.transition(StateStopped, nil, true)
	case messages.PipelineStateCompleted:
		p.transition(StateCompleted, nil, true)
	case messages.PipelineStateFailed:
		errMsg := "pipeline failed on server"
		if exception != nil {
			errMsg = fmt.Sprintf("pipeline failed: %v", exception)
		}
		p.transition(StateFailed, errors.New(errMsg), true)
	case messages.PipelineStateDisconnected:
		p.transition(StateDisconnected, nil, true)
	default:
		p.stopForError(fmt.Errorf("parse pipeline state: unknown state %d", stateVal), StateFailed)
	}
}

// handleHostCall processes a PIPELINE_HOST_CALL message and sends a response.
func (p *Pipeline) handleHostCall(ctx context.Context, msg *messages.Message) error {
	// Decode the RemoteHostCall from the message data
	call, err := host.DecodeRemoteHostCallWithEncryption(msg.Data, p.EncryptionProvider())
	if err != nil {
		return fmt.Errorf("decode host call: %w", err)
	}

	// Execute the host callback
	h := p.transport.Host()
	response := host.NewCallbackHandler(h).HandleCallContext(ctx, call)
	if !call.RequiresResponse() {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	responseData, err := host.EncodeRemoteHostResponseWithEncryption(response, p.EncryptionProvider())
	if err != nil {
		return fmt.Errorf("encode host response: %w", err)
	}

	// Send PIPELINE_HOST_RESPONSE message
	responseMsg := messages.NewPipelineHostResponse(p.runspaceID, p.id, responseData)
	if err := p.transport.SendMessage(ctx, responseMsg); err != nil {
		return fmt.Errorf("send host response: %w", err)
	}

	return nil
}

// EncryptionProvider returns the owning session's provider, if negotiated.
func (p *Pipeline) EncryptionProvider() serialization.EncryptionProvider {
	if transport, ok := p.transport.(interface {
		EncryptionProvider() serialization.EncryptionProvider
	}); ok {
		return transport.EncryptionProvider()
	}
	return nil
}

func isTerminal(state State) bool {
	return state == StateCompleted || state == StateFailed || state == StateStopped || state == StateDisconnected
}

// transition updates the state and signals completion if needed.
func (p *Pipeline) transition(newState State, err error, remote bool) {
	p.mu.Lock()
	// A local cancellation can finish first. Still record a peer terminal
	// notice or acknowledgment without changing the caller's original error.
	if remote && isTerminal(newState) {
		p.remoteDone = true
		p.signalPending = false
	}
	if p.state == newState || isTerminal(p.state) || (p.state == StateStopping && !isTerminal(newState)) {
		p.mu.Unlock()
		return
	}
	p.state = newState
	// A terminal notification may race with a protocol stop. Retain its cause.
	if p.err == nil {
		p.err = err
	} else if err != nil {
		p.err = errors.Join(p.err, err)
	}
	if !isTerminal(newState) {
		p.mu.Unlock()
		return
	}
	hooks := p.completionHooks
	p.completionHooks = nil
	p.cancel()
	p.mu.Unlock()

	// Cancellation releases any delivery waiting for buffer space. Serialize
	// channel closure with delivery so racing cancellation cannot panic.
	p.streamMu.Lock()
	close(p.outputCh)
	close(p.errorCh)
	close(p.warningCh)
	close(p.verboseCh)
	close(p.debugCh)
	close(p.progressCh)
	close(p.informationCh)
	p.streamMu.Unlock()

	for _, fn := range hooks {
		fn()
	}
	close(p.doneCh)
}

// Fail transitions the pipeline to StateFailed with the given error.
// This is used by the runspace pool to signal a fatal transport error.
func (p *Pipeline) Fail(err error) {
	p.transition(StateFailed, err, false)
}
