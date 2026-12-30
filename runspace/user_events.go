package runspace

import "github.com/smnsjas/go-psrpcore/messages"

// UserEvents subscribes to USER_EVENT messages (MS-PSRP 3.1.5.4.12).
// Call it before registering remote events. All callers share one channel,
// which closes when the pool terminates. The pool forwards the original
// payload without interpreting it. If the 16-message buffer fills, it drops
// the newest event and logs a warning so other commands can still progress.
func (p *Pool) UserEvents() <-chan *messages.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.userEvents == nil {
		p.userEvents = make(chan *messages.Message, 16)
		if p.terminated {
			close(p.userEvents)
		}
	}
	return p.userEvents
}

func (p *Pool) deliverUserEvent(msg *messages.Message) {
	p.mu.RLock()
	if p.state != StateOpened || p.userEvents == nil {
		p.mu.RUnlock()
		return
	}
	select {
	case p.userEvents <- msg:
		p.mu.RUnlock()
	default:
		p.mu.RUnlock()
		p.logWarn("dropping USER_EVENT because the event buffer is full")
	}
}
