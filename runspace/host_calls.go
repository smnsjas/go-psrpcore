package runspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

type hostCallJob struct {
	ctx               context.Context
	msg               *messages.Message
	allowExchange     bool
	completedNormally func() bool
	complete          func(error)
}

// QueuePipelineHostCall schedules a callback from a pipeline on the same
// ordered queue used by pool callbacks. One-way calls may run after a normal
// pipeline completion. complete receives the callback's execution error.
func (p *Pool) QueuePipelineHostCall(
	ctx context.Context, msg *messages.Message, completedNormally func() bool, complete func(error),
) error {
	return p.enqueueHostCall(hostCallJob{
		ctx: ctx, msg: msg, allowExchange: true, completedNormally: completedNormally, complete: complete,
	})
}

func (p *Pool) enqueueHostCall(job hostCallJob) error {
	p.hostCallsMu.Lock()
	defer p.hostCallsMu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if len(p.hostCalls) >= DefaultMaxConcurrentHostCalls {
		return fmt.Errorf("host callback queue is full (%d calls)", DefaultMaxConcurrentHostCalls)
	}
	p.hostCalls = append(p.hostCalls, job)
	if len(p.hostCalls) == 1 {
		go p.runHostCalls()
	}
	return nil
}

// At most one callback is executing per pool. Keeping the running callback
// at the head of the queue includes it in the outstanding-call budget.
func (p *Pool) runHostCalls() {
	for {
		p.hostCallsMu.Lock()
		job := p.hostCalls[0]
		p.hostCallsMu.Unlock()

		job.complete(p.handleHostCall(job))

		p.hostCallsMu.Lock()
		p.hostCalls[0] = hostCallJob{}
		p.hostCalls = p.hostCalls[1:]
		if len(p.hostCalls) == 0 {
			p.hostCalls = nil
			p.hostCallsMu.Unlock()
			return
		}
		p.hostCallsMu.Unlock()
	}
}

func (p *Pool) handleHostCall(job hostCallJob) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if ctxErr := job.ctx.Err(); ctxErr != nil && (job.completedNormally == nil || !job.completedNormally()) {
		return ctxErr
	}
	call, err := host.DecodeRemoteHostCallWithEncryption(job.msg.Data, p.EncryptionProvider())
	if err != nil {
		return fmt.Errorf("decode host call: %w", err)
	}
	reply := call.RequiresResponse()
	parent, stopNotification := job.callbackContext(reply)
	defer stopNotification()
	ctx, cancel := p.operationContext(parent)
	defer cancel()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	response := p.callHost(ctx, call)
	if !reply {
		return nil
	}
	return p.sendHostResponse(ctx, job, call, response)
}

func (job hostCallJob) callbackContext(reply bool) (context.Context, context.CancelFunc) {
	if reply || job.completedNormally == nil {
		return job.ctx, func() {}
	}
	// Successful pipeline completion cancels the command context, but a
	// previously accepted one-way notification has no response to abandon.
	ctx, cancel := context.WithCancel(context.WithoutCancel(job.ctx))
	stop := context.AfterFunc(job.ctx, func() {
		if !job.completedNormally() {
			cancel()
		}
	})
	if job.ctx.Err() != nil && !job.completedNormally() {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

func (p *Pool) sendHostResponse(
	ctx context.Context, job hostCallJob, call *host.RemoteHostCall, response *host.RemoteHostResponse,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if response == nil {
		return fmt.Errorf("%w: missing response for host method %v", ErrProtocolViolation, call.MethodID)
	}
	responseCopy := *response
	responseCopy.CallID, responseCopy.MethodID = call.CallID, call.MethodID
	data, err := p.encodeHostResponse(ctx, job.allowExchange, &responseCopy)
	if err != nil {
		return fmt.Errorf("encode host response: %w", err)
	}
	state := p.State()
	if state != StateOpened && state != StateOpening && state != StateConnecting {
		return ErrNotOpen
	}
	if job.msg.PipelineID == uuid.Nil {
		return p.sendMessage(ctx, messages.NewRunspaceHostResponse(p.id, data))
	}
	// The pipeline may have been stopped while the user was answering or
	// while the pool was negotiating the session key.
	if pl, ok := p.Pipeline(job.msg.PipelineID); !ok || pl.State() != pipeline.StateRunning {
		return nil
	}
	return p.sendMessage(ctx, messages.NewPipelineHostResponse(p.id, job.msg.PipelineID, data))
}

func (p *Pool) encodeHostResponse(
	ctx context.Context, allowExchange bool, response *host.RemoteHostResponse,
) ([]byte, error) {
	// Let the codec discover protected values at any nesting depth. It emits
	// no bytes on failure and cannot expose a secure value without a key.
	provider := p.EncryptionProvider()
	data, err := host.EncodeRemoteHostResponseWithEncryption(response, provider)
	if allowExchange && provider == nil && errors.Is(err, serialization.ErrNoSessionKey) {
		if exchangeErr := p.ExchangeSessionKey(ctx); exchangeErr != nil {
			return nil, exchangeErr
		}
		data, err = host.EncodeRemoteHostResponseWithEncryption(response, p.EncryptionProvider())
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProtocolViolation, err)
	}
	return data, nil
}

func (p *Pool) callHost(ctx context.Context, call *host.RemoteHostCall) *host.RemoteHostResponse {
	p.mu.RLock()
	h, handler := p.host, p.hostCallbackHandler
	p.mu.RUnlock()
	if h, ok := h.(interface {
		HandleHostCall(context.Context, *host.RemoteHostCall) *host.RemoteHostResponse
	}); ok {
		return h.HandleHostCall(ctx, call)
	}
	return handler.HandleCallContext(ctx, call)
}
