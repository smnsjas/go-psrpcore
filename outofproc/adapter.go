package outofproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	maxPendingBytes    = 4 << 20
	pendingPacketCost  = 64
	maxPendingControls = 1024
	defaultAckTimeout  = 5 * time.Second
	readerCloseTimeout = time.Second
)

// ErrReaderStillBlocked means an adapter's reader did not exit during Close.
var ErrReaderStillBlocked = errors.New("out-of-process reader did not stop")

type controlKey struct {
	ack PacketType
	id  uuid.UUID
}

type controlRequest struct {
	done chan struct{}
	err  error // Written before done closes.
}

// Adapter implements the client side of OutOfProcess framing and supplies
// the runspace package with raw fragment I/O.
type Adapter struct {
	transport *Transport

	ctx           context.Context
	cancel        context.CancelFunc
	readLoopDone  chan struct{}
	interruptDone chan struct{}
	interruptErr  error // Written before interruptDone closes.

	mu           sync.Mutex
	pending      [][]byte
	pendingBytes int
	packetLimit  int
	readOffset   int
	changed      chan struct{}
	readErr      error

	ackTimeout    time.Duration
	inflight      map[controlKey]*controlRequest
	commands      map[uuid.UUID]struct{}
	closing       bool
	sessionClosed bool

	onCommandAck func(uuid.UUID)
	onCloseAck   func(uuid.UUID)
	onSignalAck  func(uuid.UUID)
}

// NewAdapterWithContext creates a client adapter. It uses NullGUID for
// session framing. The runspace ID is retained in the signature for callers
// that associate this adapter with a particular runspace.
func NewAdapterWithContext(ctx context.Context, transport *Transport, _ uuid.UUID) *Adapter {
	ctx, cancel := context.WithCancel(ctx)
	a := &Adapter{
		transport:    transport,
		ctx:          ctx,
		cancel:       cancel,
		readLoopDone: make(chan struct{}),
		ackTimeout:   defaultAckTimeout,
		inflight:     make(map[controlKey]*controlRequest),
		commands:     make(map[uuid.UUID]struct{}),
	}
	if transport.interruptRead != nil {
		a.interruptDone = make(chan struct{})
		context.AfterFunc(ctx, func() {
			a.interruptErr = transport.interruptRead()
			close(a.interruptDone)
		})
	}
	go a.readLoop()
	return a
}

// NewAdapter creates a client adapter for a runspace with no parent context.
func NewAdapter(transport *Transport, runspaceGUID uuid.UUID) *Adapter {
	return NewAdapterWithContext(context.Background(), transport, runspaceGUID)
}

// SetAckTimeout sets the deadline for new data and control requests that
// wait for an acknowledgment. An earlier caller deadline takes precedence.
// CloseRunspace shares one timeout across all commands and the session.
// A nonpositive duration restores the five-second default.
//
// The timer starts before sending. Interrupting a blocked write requires
// an underlying writer that supports write deadlines.
func (a *Adapter) SetAckTimeout(timeout time.Duration) {
	if timeout <= 0 {
		timeout = defaultAckTimeout
	}
	a.mu.Lock()
	a.ackTimeout = timeout
	a.mu.Unlock()
}

func (a *Adapter) ackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	a.mu.Lock()
	timeout := a.ackTimeout
	a.mu.Unlock()
	return context.WithTimeout(ctx, timeout)
}

// SetCommandAckHandler sets an observer for CommandAck packets. The observer
// runs on the receive loop and must return promptly.
func (a *Adapter) SetCommandAckHandler(handler func(uuid.UUID)) {
	a.mu.Lock()
	a.onCommandAck = handler
	a.mu.Unlock()
}

// SetCloseAckHandler sets an observer for CloseAck packets. The observer
// runs on the receive loop and must return promptly.
func (a *Adapter) SetCloseAckHandler(handler func(uuid.UUID)) {
	a.mu.Lock()
	a.onCloseAck = handler
	a.mu.Unlock()
}

// SetSignalAckHandler sets an observer for SignalAck packets. The observer
// runs on the receive loop and must return promptly.
func (a *Adapter) SetSignalAckHandler(handler func(uuid.UUID)) {
	a.mu.Lock()
	a.onSignalAck = handler
	a.mu.Unlock()
}

func (a *Adapter) readLoop() {
	err := a.receive()
	a.mu.Lock()
	a.readErr = err
	for key, req := range a.inflight {
		a.finishControl(key, req, err)
	}
	a.signalChange()
	a.mu.Unlock()
	close(a.readLoopDone)
}

func (a *Adapter) receive() error {
	for a.ctx.Err() == nil {
		packet, err := a.transport.ReceivePacket()
		if err != nil {
			if a.ctx.Err() != nil {
				return a.ctx.Err()
			}
			return err
		}
		switch packet.Type {
		case PacketTypeData:
			// PowerShell sends DataAck for client data. Server output carries
			// no acknowledgement in the opposite direction.
			if err := a.enqueue(packet.Data); err != nil {
				return err
			}
		case PacketTypeDataAck, PacketTypeCommandAck, PacketTypeCloseAck, PacketTypeSignalAck:
			a.receiveAck(packet)
		default:
			return fmt.Errorf("%w: received a client request from the PowerShell peer", ErrInvalidPacket)
		}
	}
	return a.ctx.Err()
}

func (a *Adapter) receiveAck(packet *Packet) {
	key := controlKey{packet.Type, packet.PSGuid}
	a.mu.Lock()
	var observer func(uuid.UUID)
	switch packet.Type {
	case PacketTypeCommandAck:
		observer = a.onCommandAck
	case PacketTypeCloseAck:
		observer = a.onCloseAck
	case PacketTypeSignalAck:
		observer = a.onSignalAck
	}
	if req := a.inflight[key]; req != nil {
		if packet.Type == PacketTypeCloseAck {
			delete(a.commands, packet.PSGuid)
			if packet.PSGuid == NullGUID {
				a.sessionClosed = true
			}
		}
		a.finishControl(key, req, nil)
	}
	a.mu.Unlock()
	if observer != nil {
		observer(packet.PSGuid)
	}
}

// finishControl resolves exactly the request belonging to key. Caller holds mu.
func (a *Adapter) finishControl(key controlKey, req *controlRequest, err error) {
	if a.inflight[key] == req {
		delete(a.inflight, key)
		req.err = err
		close(req.done)
	}
}

// waitChange shares one notification among current waiters. Caller holds mu.
func (a *Adapter) waitChange() <-chan struct{} {
	if a.changed == nil {
		a.changed = make(chan struct{})
	}
	return a.changed
}

// signalChange broadcasts a receive queue change. Caller holds mu.
func (a *Adapter) signalChange() {
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
}

// SetPendingPacketLimit adds a packet-count bound to the receive byte budget.
// Zero disables the additional bound. The byte budget always applies.
func (a *Adapter) SetPendingPacketLimit(n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.packetLimit = max(0, n)
	a.signalChange()
}

func (a *Adapter) enqueue(data []byte) error {
	cost := cap(data) + pendingPacketCost
	a.mu.Lock()
	defer a.mu.Unlock()
	for a.pendingBytes+cost > maxPendingBytes || (a.packetLimit > 0 && len(a.pending) >= a.packetLimit) {
		if a.closing {
			// Closing the session abandons output that cannot be delivered
			// within the queue budget. Keep the receiver moving toward CloseAck.
			return nil
		}
		// Keep reading control packets when the queue fills, and apply
		// backpressure only once another data packet needs queue space.
		changed := a.waitChange()
		a.mu.Unlock()
		select {
		case <-changed:
		case <-a.ctx.Done():
			a.mu.Lock()
			return a.ctx.Err()
		}
		a.mu.Lock()
	}
	a.pending = append(a.pending, data)
	a.pendingBytes += cost
	a.signalChange()
	return nil
}

// Read implements io.Reader. It blocks for data until the transport or context
// ends, and drains data that the transport already received before returning EOF.
func (a *Adapter) Read(p []byte) (int, error) {
	return a.ReadContext(context.Background(), p)
}

// ReadContext cancels a pending read without closing the shared transport.
// The packet receiver retains any undelivered data for the next reader.
func (a *Adapter) ReadContext(ctx context.Context, p []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for len(a.pending) == 0 {
		if a.readErr != nil {
			return 0, a.readErr
		}
		changed := a.waitChange()
		a.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			a.mu.Lock()
			return 0, ctx.Err()
		case <-a.ctx.Done():
			a.mu.Lock()
			return 0, a.ctx.Err()
		}
		a.mu.Lock()
	}
	data := a.pending[0]
	n := copy(p, data[a.readOffset:])
	a.readOffset += n
	if a.readOffset == len(data) {
		a.pendingBytes -= cap(data) + pendingPacketCost
		a.pending[0] = nil
		a.pending = a.pending[1:]
		if len(a.pending) == 0 {
			a.pending = nil
		}
		a.readOffset = 0
		a.signalChange()
	}
	return n, nil
}

// Write implements io.Writer, sending a session-level packet.
func (a *Adapter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := a.transport.sendData(a.ctx, NullGUID, StreamDefault, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// WriteContext sends a session-level packet and waits for its DataAck.
func (a *Adapter) WriteContext(ctx context.Context, p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := a.sendDataAndWait(ctx, NullGUID, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// SendCommand sends a command creation request. Use SendCommandContext to wait
// for the peer to create the command transport.
func (a *Adapter) SendCommand(id uuid.UUID) error {
	a.mu.Lock()
	switch _, exists := a.commands[id]; {
	case a.closing:
		a.mu.Unlock()
		return io.ErrClosedPipe
	case id == NullGUID || exists:
		a.mu.Unlock()
		return fmt.Errorf("%w: invalid or duplicate command GUID", ErrInvalidPacket)
	}
	a.commands[id] = struct{}{}
	a.mu.Unlock()
	if err := a.transport.sendControl(a.ctx, PacketTypeCommand, id); err != nil {
		a.mu.Lock()
		delete(a.commands, id)
		a.mu.Unlock()
		return err
	}
	return nil
}

// SendCommandContext requests command creation and waits for CommandAck.
func (a *Adapter) SendCommandContext(ctx context.Context, id uuid.UUID) error {
	return a.sendAndWait(ctx, PacketTypeCommand, controlKey{PacketTypeCommandAck, id}, false)
}

// SendPipelineData sends a pipeline fragment.
func (a *Adapter) SendPipelineData(id uuid.UUID, data []byte) error {
	return a.transport.sendData(a.ctx, id, StreamDefault, data)
}

// SendPipelineDataContext sends a pipeline fragment and waits for its DataAck.
func (a *Adapter) SendPipelineDataContext(ctx context.Context, id uuid.UUID, data []byte) error {
	return a.sendDataAndWait(ctx, id, data)
}

func (a *Adapter) sendDataAndWait(ctx context.Context, id uuid.UUID, data []byte) error {
	return a.request(ctx, controlKey{PacketTypeDataAck, id}, false, func(ctx context.Context) error {
		return a.transport.sendData(ctx, id, StreamDefault, data)
	})
}

// SendSignal requests a pipeline stop. Use SignalPipeline to wait for the
// server to acknowledge the request.
func (a *Adapter) SendSignal(id uuid.UUID) error {
	return a.transport.sendControl(a.ctx, PacketTypeSignal, id)
}

// SignalPipeline requests a pipeline stop and waits for SignalAck.
func (a *Adapter) SignalPipeline(ctx context.Context, id uuid.UUID) error {
	return a.sendAndWait(ctx, PacketTypeSignal, controlKey{PacketTypeSignalAck, id}, false)
}

// ClosePipeline requests pipeline teardown and waits for CloseAck.
func (a *Adapter) ClosePipeline(id uuid.UUID) error {
	// The original method also supports commands created through Transport.
	return a.sendAndWait(context.Background(), PacketTypeClose, controlKey{PacketTypeCloseAck, id}, false)
}

// ClosePipelineContext requests teardown of a command opened through this
// adapter and waits for CloseAck. An already closed command requires no
// further request.
func (a *Adapter) ClosePipelineContext(ctx context.Context, id uuid.UUID) error {
	return a.sendAndWait(ctx, PacketTypeClose, controlKey{PacketTypeCloseAck, id}, true)
}

// CloseRunspace closes remaining command transports before closing the session.
func (a *Adapter) CloseRunspace(ctx context.Context, _ uuid.UUID) error {
	ctx, cancel := a.ackContext(ctx)
	defer cancel()

	a.mu.Lock()
	a.closing = true
	a.signalChange()
	ids := make([]uuid.UUID, 0, len(a.commands))
	for id := range a.commands {
		ids = append(ids, id)
	}
	a.mu.Unlock()

	var closeErr error
	for _, id := range ids {
		a.mu.Lock()
		creation := a.inflight[controlKey{PacketTypeCommandAck, id}]
		a.mu.Unlock()
		if creation != nil {
			if err := waitControl(ctx, creation); err != nil {
				closeErr = errors.Join(closeErr, fmt.Errorf("wait for command creation before closing: %w", err))
				continue
			}
		}
		if err := a.sendAndWait(ctx, PacketTypeClose, controlKey{PacketTypeCloseAck, id}, true); err != nil {
			closeErr = errors.Join(closeErr, err)
		}
	}
	return errors.Join(closeErr, a.ClosePipelineContext(ctx, NullGUID))
}

func (a *Adapter) sendAndWait(ctx context.Context, typ PacketType, key controlKey, trackedOnly bool) error {
	return a.request(ctx, key, trackedOnly, func(ctx context.Context) error {
		return a.transport.sendControl(ctx, typ, key.id)
	})
}

func (a *Adapter) request(
	ctx context.Context, key controlKey, trackedOnly bool, send func(context.Context) error,
) error {
	if err := a.ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", key.ack, err)
	}
	ctx, cancel := a.ackContext(ctx)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()

	for {
		req, sendNew, err := a.registerControl(ctx, key, trackedOnly)
		if err != nil {
			return fmt.Errorf("%s: %w", key.ack, err)
		}
		if req == nil {
			return nil
		}
		if sendNew {
			if err := send(ctx); err != nil {
				a.mu.Lock()
				if key.ack == PacketTypeCommandAck && a.inflight[key] == req {
					delete(a.commands, key.id)
				}
				a.finishControl(key, req, err)
				a.mu.Unlock()
				return fmt.Errorf("send request for %s: %w", key.ack, err)
			}
		}

		if err := waitControl(ctx, req); err != nil {
			return fmt.Errorf("wait for %s: %w", key.ack, err)
		}
		if sendNew || key.ack != PacketTypeDataAck {
			return nil
		}
		// A prior data operation consumed this acknowledgement. Register our
		// own before sending another fragment with the same GUID.
	}
}

func (a *Adapter) registerControl(
	ctx context.Context, key controlKey, trackedOnly bool,
) (*controlRequest, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if key.ack == PacketTypeCloseAck && key.id == NullGUID && a.sessionClosed {
		return nil, false, nil
	}
	if a.readErr != nil {
		return nil, false, a.readErr
	}
	if req := a.inflight[key]; req != nil {
		return req, false, nil
	}
	if key.ack == PacketTypeCloseAck {
		_, active := a.commands[key.id]
		if trackedOnly && key.id != NullGUID && !active {
			return nil, false, nil
		}
	}
	if len(a.inflight) >= maxPendingControls {
		return nil, false, errors.New("too many unacknowledged out-of-process requests")
	}
	if key.ack == PacketTypeCommandAck {
		ready, err := a.canOpenCommand(key.id)
		if !ready || err != nil {
			return nil, false, err
		}
		a.commands[key.id] = struct{}{}
	}
	req := &controlRequest{done: make(chan struct{})}
	a.inflight[key] = req
	return req, true, nil
}

func (a *Adapter) canOpenCommand(id uuid.UUID) (bool, error) {
	if a.closing {
		return false, io.ErrClosedPipe
	}
	if id == NullGUID {
		return false, fmt.Errorf("%w: invalid command GUID", ErrInvalidPacket)
	}
	_, exists := a.commands[id]
	return !exists, nil
}

func waitControl(ctx context.Context, req *controlRequest) error {
	select {
	case <-req.done:
		return req.err
	case <-ctx.Done():
		select {
		case <-req.done:
			return req.err
		default:
			// The caller leaves, but the operation retains its wire slot
			// until the outstanding acknowledgement arrives or the link ends.
			return ctx.Err()
		}
	}
}

// Close cancels local I/O and joins the receiver. Remote teardown is handled
// separately by CloseRunspace. A non-interruptible borrowed reader may require
// its owner to unblock it before Close can complete successfully.
func (a *Adapter) Close() error {
	a.cancel()

	timer := time.NewTimer(readerCloseTimeout)
	defer timer.Stop()
	select {
	case <-a.readLoopDone:
	case <-timer.C:
		return ErrReaderStillBlocked
	}
	if a.interruptDone != nil {
		select {
		case <-a.interruptDone:
			return a.interruptErr
		case <-timer.C:
			return ErrReaderStillBlocked
		}
	}
	return nil
}

// Transport returns the underlying packet transport.
func (a *Adapter) Transport() *Transport {
	return a.transport
}
