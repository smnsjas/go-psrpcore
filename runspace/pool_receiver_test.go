package runspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
)

func TestPoolReceiverLifecycle(t *testing.T) {
	for _, tc := range []struct {
		state State
		want  error
	}{
		{StateClosed, nil},
		{StateDisconnected, nil},
		{StateBroken, io.ErrClosedPipe},
	} {
		t.Run(tc.state.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tr := newMockTransport()
				p := New(idlePeer{tr}, uuid.New())
				defer p.cancel()
				p.ResumeOpened()
				queuePoolData(t, tr, p, messages.MessageTypeUserEvent, "<S>event</S>")
				events := p.UserEvents()
				done, err := p.StartPoolReceiver()
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait() // The next read blocks until cancellation.
				if len(events) != 1 || len(done) != 0 {
					t.Fatal("receiver did not continue after the event")
				}
				switch tc.state {
				case StateClosed:
					err = p.Close(t.Context())
				case StateDisconnected:
					err = p.Disconnect()
				case StateBroken:
					p.Fail(fmt.Errorf("pool failed: %w", tc.want))
				}
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(done) != 1 || !errors.Is(<-done, tc.want) || p.State() != tc.state {
					t.Fatalf("receiver result not published in state %s", p.State())
				}
				if _, ok := <-done; ok {
					t.Error("completion channel did not close")
				}
			})
		})
	}
}

func TestPoolReceiverExclusive(t *testing.T) {
	p := New(quietConnectTransport{}, uuid.New())
	defer p.cancel()
	if _, err := p.StartPoolReceiver(); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("receiver before opening: %v", err)
	}
	p.ResumeOpened()
	done, err := p.StartPoolReceiver()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.StartPoolReceiver(); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("duplicate receiver: %v", err)
	}
	if _, err := p.ReceiveApplicationPrivateData(t.Context()); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("competing handshake read: %v", err)
	}
	if err := p.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p.ResumeOpened()
	p.StartDispatchLoop()
	if _, err := p.StartPoolReceiver(); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("competing with shared dispatcher: %v", err)
	}
}

func TestPoolReceiverRejectsPipeline(t *testing.T) {
	tr := newMockTransport()
	p := New(tr, uuid.New())
	p.ResumeOpened()
	pl := adoptHostPipeline(t, p)
	if err := tr.queueMessage(messages.NewPipelineState(p.ID(), pl.ID(), messages.PipelineStateCompleted, []byte("<I32>4</I32>"))); err != nil {
		t.Fatal(err)
	}
	done, err := p.StartPoolReceiver()
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(<-done, ErrProtocolViolation) || !errors.Is(pl.Wait(), ErrProtocolViolation) || p.State() != StateBroken {
		t.Fatal("pool stream delivered a command message")
	}
}

type timedOutPeer struct {
	*mockTransport
	reads int
}

func (tr *timedOutPeer) Read(data []byte) (int, error) {
	tr.reads++
	if tr.reads == 1 {
		return 0, fmt.Errorf("poll: %w", context.DeadlineExceeded)
	}
	return tr.mockTransport.Read(data)
}

func TestPoolReceiverTimeout(t *testing.T) {
	tr := &timedOutPeer{mockTransport: newMockTransport()}
	p := New(tr, uuid.New())
	p.ResumeOpened()
	done, err := p.StartPoolReceiver()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) || tr.reads != 1 {
		t.Fatalf("receiver error=%v reads=%d", err, tr.reads)
	}
}
