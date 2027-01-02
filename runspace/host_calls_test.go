package runspace

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/pipeline"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	voidHostCallID    = -100
	firstNotice       = "first"
	secondNotice      = "second"
	interruptedNotice = "interrupted"
)

type orderedTestHost struct {
	*host.NullHost
	calls chan host.MethodID
}

type notificationTestHost struct {
	*host.NullHost
	called  chan string
	release chan struct{}
}

func (h notificationTestHost) HandleHostCall(ctx context.Context, call *host.RemoteHostCall) *host.RemoteHostResponse {
	if call.MethodID != host.MethodIDWriteLine2 {
		h.called <- "prompt"
		return nil
	}
	line := call.MethodParameters[0].(string)
	h.called <- line
	if line == firstNotice {
		select {
		case <-h.release:
		case <-ctx.Done():
			h.called <- interruptedNotice
		}
	}
	return nil
}

func TestOneWayCallWithPositiveID(t *testing.T) {
	tr := newMockTransport()
	p := New(tr, uuid.New())
	defer p.cleanup(StateClosed, nil)
	h := notificationTestHost{host.NewNullHost(), make(chan string, 1), nil}
	if err := p.SetHost(h); err != nil {
		t.Fatal(err)
	}
	p.ResumeOpened()
	data, err := host.EncodeRemoteHostCall(&host.RemoteHostCall{
		CallID: 9, MethodID: host.MethodIDWriteLine2, MethodParameters: []any{secondNotice},
	})
	if err != nil {
		t.Fatal(err)
	}
	job := hostCallJob{ctx: t.Context(), msg: messages.NewRunspaceHostCall(p.ID(), data)}
	if err := p.handleHostCall(job); err != nil {
		t.Fatal(err)
	}
	if len(h.called) != 1 || <-h.called != secondNotice || tr.writeBuf.Len() != 0 {
		t.Fatal("expected local notification without a response")
	}
}

func adoptHostPipeline(t *testing.T, pool *Pool) *pipeline.Pipeline {
	t.Helper()
	pl := pipeline.NewWithID(pool, pool.ID(), uuid.New())
	if err := pool.AdoptPipeline(pl); err != nil {
		t.Fatal(err)
	}
	return pl
}

type failedPoolReply struct {
	*remoteCloseTransport
	attempts int
}

func (tr *failedPoolReply) ReadContext(ctx context.Context, data []byte) (int, error) {
	return idlePeer{tr.mockTransport}.ReadContext(ctx, data)
}

func (tr *failedPoolReply) SendHostResponse(_ context.Context, id uuid.UUID, parts [][]byte) error {
	if id == uuid.Nil && len(parts) > 0 {
		tr.attempts++
	}
	return io.ErrClosedPipe
}

func TestPoolHostReplyFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &failedPoolReply{remoteCloseTransport: &remoteCloseTransport{
			newMockTransport(), make(chan uuid.UUID, 2), make(chan error, 1),
		}}
		tr.result <- nil
		p := New(tr, uuid.New())
		p.ResumeOpened()
		payload, err := host.EncodeRemoteHostCall(&host.RemoteHostCall{CallID: 1, MethodID: host.MethodIDGetName})
		if err != nil {
			t.Fatal(err)
		}
		if err = tr.queueMessage(messages.NewRunspaceHostCall(p.ID(), payload)); err != nil {
			t.Fatal(err)
		}
		done, err := p.StartPoolReceiver()
		if err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, io.ErrClosedPipe) || errors.Is(err, ErrProtocolViolation) {
			t.Fatalf("lost host response failure: %v", err)
		}
		synctest.Wait()
		if tr.attempts != 1 || p.State() != StateBroken || len(tr.started) != 1 || <-tr.started != p.ID() {
			t.Fatalf("replies=%d, state=%s, closes=%d", tr.attempts, p.State(), len(tr.started))
		}
	})
}

type failedKeyWrite struct{ quietConnectTransport }

func (failedKeyWrite) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestHostReplyErrorClassification(t *testing.T) {
	p := New(failedKeyWrite{}, uuid.New())
	defer p.cancel()
	p.ResumeOpened()
	p.StartDispatchLoop()
	call := &host.RemoteHostCall{CallID: 1, MethodID: host.MethodIDReadLine}
	job := hostCallJob{msg: &messages.Message{}, allowExchange: true}
	if err := p.sendHostResponse(t.Context(), job, call, nil); !errors.Is(err, ErrProtocolViolation) {
		t.Fatalf("missing reply: %v", err)
	}
	bad := &host.RemoteHostResponse{ReturnValue: make(chan int)}
	err := p.sendHostResponse(t.Context(), job, call, bad)
	if !errors.Is(err, ErrProtocolViolation) || !errors.Is(err, serialization.ErrUnsupportedType) {
		t.Fatalf("invalid reply: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = p.sendHostResponse(ctx, job, call, nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrProtocolViolation) {
		t.Fatalf("canceled reply: %v", err)
	}
	protected := &host.RemoteHostResponse{ReturnValue: &objects.SecureString{}}
	err = p.sendHostResponse(t.Context(), job, call, protected)
	if !errors.Is(err, io.ErrClosedPipe) || errors.Is(err, ErrProtocolViolation) {
		t.Fatalf("session key send failure: %v", err)
	}
}

func TestHostResponsePreservesCallIdentity(t *testing.T) {
	tr := newMockTransport()
	pool := New(tr, uuid.New())
	defer pool.cleanup(StateClosed, nil)
	pool.ResumeOpened()
	call := &host.RemoteHostCall{CallID: 1<<40 + 7, MethodID: host.MethodIDReadLine}
	response := &host.RemoteHostResponse{CallID: 1, MethodID: host.MethodIDGetName, ReturnValue: "answer"}
	pl := adoptHostPipeline(t, pool)
	for _, id := range []uuid.UUID{uuid.Nil, pl.ID()} {
		job := hostCallJob{msg: &messages.Message{PipelineID: id}}
		if err := pool.sendHostResponse(t.Context(), job, call, response); err != nil {
			t.Fatal(err)
		}
		msg, err := tr.readMessage()
		if err != nil {
			t.Fatal(err)
		}
		want := messages.MessageTypeRunspaceHostResponse
		if id != uuid.Nil {
			want = messages.MessageTypePipelineHostResponse
		}
		if msg.Type != want || msg.RunspaceID != pool.ID() || msg.PipelineID != id || msg.Destination != messages.DestinationServer {
			t.Fatalf("response sent to wrong target: %+v", msg)
		}
		got, err := host.DecodeRemoteHostResponse(msg.Data)
		if err != nil || got.CallID != call.CallID || got.MethodID != call.MethodID || got.ReturnValue != response.ReturnValue {
			t.Fatalf("host response = %+v, %v", got, err)
		}
		if response.CallID != 1 || response.MethodID != host.MethodIDGetName {
			t.Fatal("mutated callback response")
		}
	}
}

func TestStoppingPipelineDropsHostResponse(t *testing.T) {
	tr := newMockTransport()
	pool := New(tr, uuid.New())
	defer pool.cleanup(StateClosed, nil)
	pool.ResumeOpened()
	pl := adoptHostPipeline(t, pool)
	call := &host.RemoteHostCall{CallID: 12, MethodID: host.MethodIDReadLine}
	for _, state := range []messages.PipelineState{messages.PipelineStateStopping, messages.PipelineStateStopped} {
		if err := pl.HandleMessage(messages.NewPipelineState(pool.ID(), pl.ID(), state, nil)); err != nil {
			t.Fatal(err)
		}
		job := hostCallJob{msg: &messages.Message{PipelineID: pl.ID()}}
		reply := &host.RemoteHostResponse{ReturnValue: "late reply"}
		if err := pool.sendHostResponse(t.Context(), job, call, reply); err != nil || tr.writeBuf.Len() != 0 {
			t.Fatalf("sent host reply after stop: %v", err)
		}
	}
}

func TestPipelineNotificationsHonorCompletion(t *testing.T) {
	for _, tt := range []struct {
		name      string
		complete  bool
		closePool bool
		want      string
	}{
		{name: "normal completion", complete: true, want: secondNotice},
		{name: "pipeline canceled", want: interruptedNotice},
		{name: "pool closed after completion", complete: true, closePool: true, want: interruptedNotice},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := notificationTestHost{host.NewNullHost(), make(chan string, 4), make(chan struct{})}
				release := sync.OnceFunc(func() { close(h.release) })
				defer release()
				tr := newMockTransport()
				pool := New(tr, uuid.New())
				if err := pool.SetHost(h); err != nil {
					t.Fatal(err)
				}
				pool.ResumeOpened()
				pl, err := pool.CreatePipeline("Get-Date")
				if err != nil {
					t.Fatal(err)
				}
				pl.SkipInvokeSend()
				if err := pl.Invoke(t.Context()); err != nil {
					t.Fatal(err)
				}
				for _, line := range []string{firstNotice, secondNotice} {
					queuePipelineCall(t, pool, pl, &host.RemoteHostCall{
						CallID: voidHostCallID, MethodID: host.MethodIDWriteLine2, MethodParameters: []any{line},
					})
				}
				queuePipelineCall(t, pool, pl, &host.RemoteHostCall{CallID: 1, MethodID: host.MethodIDReadLine})
				synctest.Wait()
				assertHostNotification(t, h.called, firstNotice)
				if tt.complete {
					pool.dispatchPipelineMessage(messages.NewPipelineState(
						pool.ID(), pl.ID(), messages.PipelineStateCompleted, []byte(`<I32>4</I32>`),
					))
				} else {
					pl.Cancel()
				}
				if tt.closePool {
					if err := pool.Close(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				release()
				synctest.Wait()
				assertHostNotification(t, h.called, tt.want)
				if len(h.called) != 0 || tr.writeBuf.Len() != 0 {
					t.Fatal("a canceled callback ran or sent a response")
				}
			})
		})
	}
}

func queuePipelineCall(t *testing.T, pool *Pool, pl *pipeline.Pipeline, call *host.RemoteHostCall) {
	t.Helper()
	data, err := host.EncodeRemoteHostCall(call)
	if err != nil {
		t.Fatal(err)
	}
	if err := pl.HandleMessage(messages.NewPipelineHostCall(pool.ID(), pl.ID(), data)); err != nil {
		t.Fatal(err)
	}
}

func assertHostNotification(t *testing.T, called <-chan string, want string) {
	t.Helper()
	select {
	case got := <-called:
		if got != want {
			t.Fatalf("host notification = %q, want %q", got, want)
		}
	default:
		t.Fatalf("missing host notification %q", want)
	}
}

func (h orderedTestHost) HandleHostCall(ctx context.Context, call *host.RemoteHostCall) *host.RemoteHostResponse {
	h.calls <- call.MethodID
	if call.MethodID == host.MethodIDReadLine {
		<-ctx.Done()
	}
	return nil
}

func TestHostCallsShareBoundedQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newMockTransport()
		pool := New(tr, uuid.New())
		clientHost := orderedTestHost{host.NewNullHost(), make(chan host.MethodID, DefaultMaxConcurrentHostCalls)}
		if err := pool.SetHost(clientHost); err != nil {
			t.Fatal(err)
		}
		pool.ResumeOpened()
		pl, err := pool.CreatePipeline("Get-Date")
		if err != nil {
			t.Fatal(err)
		}
		pl.SkipInvokeSend()
		if err = pl.Invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		blocking, err := host.EncodeRemoteHostCall(&host.RemoteHostCall{CallID: 1, MethodID: host.MethodIDReadLine})
		if err != nil {
			t.Fatal(err)
		}
		pool.dispatchPipelineMessage(messages.NewPipelineHostCall(pool.ID(), pl.ID(), blocking))
		synctest.Wait()
		if got := <-clientHost.calls; got != host.MethodIDReadLine {
			t.Fatalf("first callback = %v", got)
		}

		notice, err := host.EncodeRemoteHostCall(&host.RemoteHostCall{
			CallID: voidHostCallID, MethodID: host.MethodIDWriteLine2, MethodParameters: []any{"notice"},
		})
		if err != nil {
			t.Fatal(err)
		}
		msg := messages.NewRunspaceHostCall(pool.ID(), notice)
		for range DefaultMaxConcurrentHostCalls - 1 {
			if _, dispatchErr := pool.dispatchPoolMessage(t.Context(), msg); dispatchErr != nil {
				t.Fatal(dispatchErr)
			}
		}
		if _, dispatchErr := pool.dispatchPoolMessage(t.Context(), msg); dispatchErr == nil {
			t.Fatal("runspace callback bypassed the active pipeline's queue occupancy")
		}
		if len(clientHost.calls) != 0 {
			t.Fatal("callbacks executed ahead of a pending prompt")
		}

		pl.Cancel()
		synctest.Wait()
		if got := len(clientHost.calls); got != DefaultMaxConcurrentHostCalls-1 {
			t.Fatalf("queued callbacks ran %d times after prompt cancellation", got)
		}
		if tr.writeBuf.Len() != 0 {
			t.Fatal("canceled prompt or void callback sent a response")
		}
		if err = pool.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}
