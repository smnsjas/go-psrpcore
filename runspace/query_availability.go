package runspace

import (
	"context"

	"github.com/smnsjas/go-psrpcore/messages"
)

type availabilityReply struct {
	id    int64
	count int
}

// QueryAvailableRunspaces waits for the server's reply to this particular
// request, even when a cached count exists. Zero is a valid response.
// The pool's dispatch loop must be running. Use a context with a deadline.
func (p *Pool) QueryAvailableRunspaces(ctx context.Context) (int, error) {
	reply := make(chan int, 1)
	id, err := p.beginAvailabilityQuery(reply)
	if err != nil {
		return 0, err
	}
	defer func() {
		p.availabilityMu.Lock()
		delete(p.availabilityQueries, id)
		p.availabilityMu.Unlock()
	}()
	ctx, cancel := p.operationContext(ctx)
	defer cancel()
	if err := p.sendMessage(ctx, messages.NewGetAvailableRunspaces(p.id, id)); err != nil {
		return 0, err
	}
	select {
	case count, ok := <-reply:
		if !ok {
			return 0, ErrNotOpen
		}
		return count, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Allocate IDs for both query APIs so a delayed fire-and-forget response
// cannot satisfy a subsequent request. Register before writing to the wire.
func (p *Pool) beginAvailabilityQuery(reply chan int) (int64, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.state != StateOpened {
		return 0, ErrNotOpen
	}
	p.availabilityMu.Lock()
	defer p.availabilityMu.Unlock()
	p.availabilityID++
	if reply != nil {
		if p.availabilityQueries == nil {
			p.availabilityQueries = make(map[int64]chan int)
		}
		p.availabilityQueries[p.availabilityID] = reply
	}
	return p.availabilityID, nil
}

func (p *Pool) completeAvailabilityQuery(reply availabilityReply) {
	p.availabilityMu.Lock()
	defer p.availabilityMu.Unlock()
	if ch := p.availabilityQueries[reply.id]; ch != nil {
		// Exactly one buffered send. A duplicate cannot block the dispatcher.
		delete(p.availabilityQueries, reply.id)
		ch <- reply.count
	}
}
