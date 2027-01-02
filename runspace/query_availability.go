package runspace

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/smnsjas/go-psrpcore/internal/psrpversion"
	"github.com/smnsjas/go-psrpcore/messages"
)

// Bound outstanding requests, including asynchronous probes on a silent peer.
const maxPendingAvailability = 1024

type availabilityRequest struct {
	kind   messages.MessageType
	limit  int32
	result chan availabilityReply // nil for SendGetAvailableRunspaces
}

type availabilityReply struct {
	id       int64
	count    int
	control  bool
	accepted bool
}

// SendGetAvailableRunspaces sends a query without waiting for its reply.
// A successful response updates AvailableRunspaces.
func (p *Pool) SendGetAvailableRunspaces(ctx context.Context) error {
	_, err := p.sendAvailabilityRequest(ctx, availabilityRequest{kind: messages.MessageTypeGetAvailableRunspaces})
	return err
}

// QueryAvailableRunspaces waits for the server's reply to this particular
// request, even when a cached count exists. Zero is a valid response.
// The pool's dispatch loop must be running. Use a context with a deadline.
func (p *Pool) QueryAvailableRunspaces(ctx context.Context) (int, error) {
	reply, err := p.awaitAvailability(ctx, messages.MessageTypeGetAvailableRunspaces, 0)
	return reply.count, err
}

// UpdateMinRunspaces asks the server to change the minimum on an open pool.
// It returns false with no error if the server refuses the change.
func (p *Pool) UpdateMinRunspaces(ctx context.Context, count int) (bool, error) {
	reply, err := p.awaitAvailability(ctx, messages.MessageTypeSetMinRunspaces, count)
	return reply.accepted, err
}

// UpdateMaxRunspaces asks the server to change the maximum on an open pool.
// It returns false with no error if the server refuses the change.
func (p *Pool) UpdateMaxRunspaces(ctx context.Context, count int) (bool, error) {
	reply, err := p.awaitAvailability(ctx, messages.MessageTypeSetMaxRunspaces, count)
	return reply.accepted, err
}

// ResetRunspaceState requests a clean runspace on an open PSRP 2.3 pool.
// It returns false with no error if the server refuses the reset.
func (p *Pool) ResetRunspaceState(ctx context.Context) (bool, error) {
	reply, err := p.awaitAvailability(ctx, messages.MessageTypeResetRunspaceState, 0)
	return reply.accepted, err
}

func (p *Pool) awaitAvailability(ctx context.Context, kind messages.MessageType, limit int) (availabilityReply, error) {
	result := make(chan availabilityReply, 1)
	if limit < 0 || limit > math.MaxInt32 {
		return availabilityReply{}, fmt.Errorf("runspace count out of range: %d", limit)
	}
	request := availabilityRequest{kind: kind, limit: int32(limit), result: result}
	id, err := p.sendAvailabilityRequest(ctx, request)
	if err != nil {
		return availabilityReply{}, err
	}
	select {
	case reply, ok := <-result:
		if !ok {
			return availabilityReply{}, ErrNotOpen
		}
		return reply, nil
	case <-ctx.Done():
		p.removeAvailabilityRequest(id)
		return availabilityReply{}, ctx.Err()
	}
}

func (p *Pool) sendAvailabilityRequest(ctx context.Context, request availabilityRequest) (int64, error) {
	id, err := p.registerAvailabilityRequest(request)
	if err != nil {
		return 0, err
	}
	var msg *messages.Message
	switch request.kind {
	case messages.MessageTypeGetAvailableRunspaces:
		msg = messages.NewGetAvailableRunspaces(p.id, id)
	case messages.MessageTypeSetMinRunspaces:
		msg, err = messages.NewSetMinRunspaces(p.id, id, request.limit)
	case messages.MessageTypeSetMaxRunspaces:
		msg, err = messages.NewSetMaxRunspaces(p.id, id, request.limit)
	case messages.MessageTypeResetRunspaceState:
		msg = messages.NewResetRunspaceState(p.id, id)
	}
	if err == nil {
		sendCtx, cancel := p.operationContext(ctx)
		defer cancel()
		err = p.sendMessage(sendCtx, msg)
	}
	if err != nil {
		p.removeAvailabilityRequest(id)
		return 0, err
	}
	return id, nil
}

// Register before writing so an immediate reply cannot race the caller.
// All operations share one sequence, including asynchronous probes.
func (p *Pool) registerAvailabilityRequest(request availabilityRequest) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateOpened {
		return 0, ErrNotOpen
	}
	if request.kind == messages.MessageTypeResetRunspaceState && !psrpversion.Supports23(p.serverProtocolVersion) {
		return 0, fmt.Errorf("reset requires PSRP 2.3: %w", errors.ErrUnsupported)
	}
	if len(p.availabilityQueries) >= maxPendingAvailability {
		return 0, errors.New("too many pending runspace requests")
	}
	if p.availabilityQueries == nil {
		p.availabilityQueries = make(map[int64]availabilityRequest)
	}
	p.availabilityID++
	p.availabilityQueries[p.availabilityID] = request
	return p.availabilityID, nil
}

func (p *Pool) removeAvailabilityRequest(id int64) {
	p.mu.Lock()
	delete(p.availabilityQueries, id)
	p.mu.Unlock()
}

func (p *Pool) completeAvailabilityQuery(reply availabilityReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != StateOpened {
		return
	}
	if reply.id == 0 {
		// A legacy bare count can update the cache but cannot complete a call.
		p.updateAvailability(reply.count)
		return
	}
	request, ok := p.availabilityQueries[reply.id]
	wantControl := request.kind != messages.MessageTypeGetAvailableRunspaces
	if !ok || reply.control != wantControl {
		return
	}
	delete(p.availabilityQueries, reply.id)
	switch request.kind {
	case messages.MessageTypeGetAvailableRunspaces:
		p.updateAvailability(reply.count)
	case messages.MessageTypeSetMinRunspaces:
		if reply.accepted {
			p.negotiatedMinRunspaces = int(request.limit)
		}
	case messages.MessageTypeSetMaxRunspaces:
		if reply.accepted {
			p.negotiatedMaxRunspaces = int(request.limit)
		}
	}
	if request.result != nil {
		// Exactly one buffered send. A duplicate cannot block the dispatcher.
		request.result <- reply
	}
}
