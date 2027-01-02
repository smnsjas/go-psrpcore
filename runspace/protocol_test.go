package runspace

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

func queuePoolData(t *testing.T, tr *mockTransport, pool *Pool, kind messages.MessageType, data string) {
	t.Helper()
	msg := &messages.Message{Destination: messages.DestinationClient, RunspaceID: pool.ID(), Type: kind, Data: []byte(data)}
	if err := tr.queueMessage(msg); err != nil {
		t.Fatal(err)
	}
}

const peerCapability = `<Obj RefId="0"><MS><Version N="protocolversion">2.3</Version></MS></Obj>`

func TestOpeningMessageOrder(t *testing.T) {
	for _, tt := range []struct {
		kind       messages.MessageType
		negotiated bool
	}{
		{messages.MessageTypeRunspaceHostCall, false},
		{messages.MessageTypeApplicationPrivate, false},
		{messages.MessageTypePublicKeyRequest, false},
		{messages.MessageTypePublicKeyRequest, true},
		{messages.MessageTypeEncryptedSessionKey, true},
		{messages.MessageTypeRunspaceAvailability, true},
		{messages.MessageTypeRunspacePoolInitData, true},
	} {
		tr := newMockTransport()
		p := New(tr, uuid.New())
		p.SkipHandshakeSend = true
		if tt.negotiated {
			queuePoolData(t, tr, p, messages.MessageTypeSessionCapability, peerCapability)
		}
		queuePoolData(t, tr, p, tt.kind, "<S/>")
		if err := p.Open(t.Context()); !errors.Is(err, ErrProtocolViolation) || p.State() != StateBroken {
			t.Fatalf("message %v negotiated=%t, state=%v err=%v", tt.kind, tt.negotiated, p.State(), err)
		}
		if p.sessionCrypto.ready != nil || tr.writeBuf.Len() != 0 {
			t.Fatalf("message %v triggered a premature exchange", tt.kind)
		}
	}

	const opaque = `<Obj RefId="0"><MS><S N="ApplicationPrivateData">opaque</S></MS></Obj>`
	tr := newMockTransport()
	p := New(tr, uuid.New())
	defer p.cancel()
	p.SkipHandshakeSend = true
	queuePoolData(t, tr, p, messages.MessageTypeSessionCapability, peerCapability)
	queuePoolData(t, tr, p, messages.MessageTypeApplicationPrivate, opaque)
	queuePoolData(t, tr, p, messages.MessageTypeRunspacePoolState, "<I32>2</I32>")
	if err := p.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw := p.ApplicationPrivateData()
	if string(raw) != opaque || p.ServerProtocolVersion() != protocolVersion23 {
		t.Fatalf("unexpected data or capability: %q, %q", raw, p.ServerProtocolVersion())
	}
	raw[0] = '!'
	if string(p.ApplicationPrivateData()) != opaque {
		t.Fatal("application data aliased the caller's slice")
	}
}

func TestConnectOptionalLimits(t *testing.T) {
	for _, tt := range []struct {
		props            string
		minimum, maximum int
	}{
		{"", 1, 1},
		{`<I32 N="MinRunspaces">2</I32>`, 2, 2},
		{`<I32 N="MaxRunspaces">4</I32>`, 1, 4},
		{`<I32 N="MinRunspaces">3</I32><I32 N="MaxRunspaces">7</I32>`, 3, 7},
		{`<I32 N="MaxRunspaces">0</I32>`, 0, 0},
		{`<S N="MinRunspaces">1</S>`, 0, 0},
		{`<I32 N="MinRunspaces">9</I32><I32 N="MaxRunspaces">1</I32>`, 0, 0},
	} {
		tr := newMockTransport()
		p := New(tr, uuid.New())
		t.Cleanup(p.cancel)
		if _, err := p.GetConnectHandshakeFragments(); err != nil || p.State() != StateConnecting {
			t.Fatalf("start connect: state=%s err=%v", p.State(), err)
		}
		if _, err := p.GetConnectHandshakeFragments(); !errors.Is(err, ErrAlreadyOpen) {
			t.Fatalf("duplicate connect: %v", err)
		}
		queuePoolData(t, tr, p, messages.MessageTypeSessionCapability, peerCapability)
		queuePoolData(t, tr, p, messages.MessageTypeRunspacePoolInitData, `<Obj RefId="0"><MS>`+tt.props+`</MS></Obj>`)
		err := p.ProcessConnectResponse(tr.readBuf.Bytes())
		if tt.maximum == 0 {
			if err == nil || p.State() == StateOpened {
				t.Fatalf("bad limits accepted: %s", tt.props)
			}
			continue
		}
		if err != nil || p.negotiatedMinRunspaces != tt.minimum || p.negotiatedMaxRunspaces != tt.maximum {
			t.Fatalf("props=%s got min=%d max=%d err=%v", tt.props, p.negotiatedMinRunspaces, p.negotiatedMaxRunspaces, err)
		}
	}
}

func TestStreamConnectLimits(t *testing.T) {
	tr := newMockTransport()
	p := New(idlePeer{tr}, uuid.New())
	defer p.cancel()
	queuePoolData(t, tr, p, messages.MessageTypeSessionCapability, peerCapability)
	queuePoolData(t, tr, p, messages.MessageTypeRunspacePoolInitData, `<Obj RefId="0"><MS><I32 N="MaxRunspaces">6</I32></MS></Obj>`)
	queuePoolData(t, tr, p, messages.MessageTypeRunspacePoolState, "<I32>2</I32>")
	if err := p.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.Connect(t.Context()); !errors.Is(err, ErrAlreadyOpen) {
		t.Fatalf("duplicate stream connect: %v", err)
	}
	if _, maxVal := p.RunspaceUtilization(); maxVal != 6 {
		t.Fatalf("stream connect did not apply initialization: maximum=%d", maxVal)
	}
}

func TestPoolFailureScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &remoteCloseTransport{newMockTransport(), make(chan uuid.UUID, 1), make(chan error, 1)}
		p := New(tr, uuid.New())
		p.ResumeOpened()
		pl := pipeline.NewWithID(p, p.ID(), uuid.New())
		if err := p.AdoptPipeline(pl); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() {
			_, err := p.UpdateMaxRunspaces(t.Context(), 4)
			result <- err
		}()
		synctest.Wait()
		p.Fail(io.ErrUnexpectedEOF)
		p.Fail(io.ErrClosedPipe)
		if p.State() != StateBroken || len(p.GetActivePipelineIDs()) != 0 || len(tr.started) != 0 {
			t.Fatal("external failure did not stay local or leaked a pipeline")
		}
		if !errors.Is(pl.Wait(), io.ErrUnexpectedEOF) || !errors.Is(<-result, ErrNotOpen) {
			t.Fatal("failure did not reach the pipeline and pending control")
		}
	})
}

func TestPoolProtocolFailureCleanup(t *testing.T) {
	for _, kind := range []messages.MessageType{messages.MessageTypeRunspacePoolState, messages.MessageTypeRunspaceAvailability, messages.MessageTypeRunspaceHostCall} {
		synctest.Test(t, func(t *testing.T) {
			tr := &remoteCloseTransport{newMockTransport(), make(chan uuid.UUID, 1), make(chan error, 1)}
			tr.result <- nil
			p := New(tr, uuid.New())
			p.ResumeOpened()
			if kind == messages.MessageTypeRunspaceHostCall {
				msg := messages.NewRunspaceHostCall(p.ID(), []byte("<malformed"))
				if _, err := p.dispatchPoolMessage(p.ctx, msg); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
			} else {
				queuePoolData(t, tr.mockTransport, p, kind, "<malformed")
				p.dispatchLoop(p.ctx)
			}
			if p.State() != StateBroken || len(tr.started) != 1 || <-tr.started != p.ID() {
				t.Fatalf("message %v: state=%s, remote closes=%d", kind, p.State(), len(tr.started))
			}
			state := messages.NewRunspacePoolStateMessage(p.ID(), messages.RunspacePoolStateOpened, []byte("<I32>2</I32>"))
			if _, err := p.dispatchPoolMessage(t.Context(), state); err != nil || p.State() != StateBroken {
				t.Fatalf("terminal state changed on late message: %v", err)
			}
		})
	}
}

type gatedCommand struct {
	*mockTransport
	created chan uuid.UUID
	ack     chan struct{}
}

func (g gatedCommand) SendCommandContext(ctx context.Context, id uuid.UUID) error {
	g.created <- id
	select {
	case <-g.ack:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestCommandAcceptanceGatesInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := gatedCommand{newMockTransport(), make(chan uuid.UUID), make(chan struct{})}
		p := New(tr, uuid.New())
		defer p.cancel()
		p.ResumeOpened()
		result := make(chan error, 1)
		go func() {
			pl, err := p.CreatePipeline("Get-Date")
			if err == nil {
				err = pl.Invoke(t.Context())
			}
			result <- err
		}()
		id := <-tr.created
		pl, ok := p.Pipeline(id)
		if !ok || pl.State() != pipeline.StateNotStarted {
			t.Fatal("command not reserved before acknowledgment")
		}
		if err := pl.SendInput(t.Context(), 1); !errors.Is(err, pipeline.ErrInvalidState) {
			t.Fatalf("early input: %v", err)
		}
		if err := pl.HandleMessage(messages.NewPipelineHostCall(p.ID(), id, nil)); !errors.Is(err, pipeline.ErrInvalidState) {
			t.Fatalf("early host call: %v", err)
		}
		close(tr.ack)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if err := pl.SendInput(t.Context(), 2); err != nil {
			t.Fatal(err)
		}
	})
}

func TestResumeDispatchAfterDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := uuid.New()
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }()
		// A borrowed reader may not unblock until after the next attachment.
		p := New(struct {
			io.Reader
			io.Writer
		}{reader, io.Discard}, id)
		defer p.cancel()
		p.ResumeOpened()
		p.StartDispatchLoop()
		pl := pipeline.NewWithID(p, id, uuid.New())
		if err := p.AdoptPipeline(pl); err != nil {
			t.Fatal(err)
		}
		first, err := (&fragments.Fragment{ObjectID: 1, Start: true, Data: []byte("partial")}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(first); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if p.assembler.Pending() != 1 {
			t.Fatal("first stream did not buffer the partial object")
		}
		if err := p.Disconnect(); err != nil {
			t.Fatal(err)
		}
		if p.State() != StateDisconnected || !errors.Is(pl.Wait(), context.Canceled) || len(p.GetActivePipelineIDs()) != 0 {
			t.Fatal("disconnect leaked local command state")
		}
		next := newMockTransport()
		p.SetTransport(next)
		events := p.UserEvents()
		// The new stream begins again at object ID 1.
		queuePoolData(t, next, p, messages.MessageTypeUserEvent, "<S>resumed</S>")
		queuePoolData(t, next, p, messages.MessageTypeRunspacePoolState, "<I32>4</I32>")
		queuePoolData(t, next, p, messages.MessageTypeRunspacePoolState, "<I32>3</I32>")
		p.ResumeOpened()
		p.StartDispatchLoop()
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if p.ID() != id || p.State() != StateClosed || len(events) != 1 {
			t.Fatalf("resumed state=%s events=%d", p.State(), len(events))
		}
		if err := p.SendMessage(t.Context(), messages.NewGetAvailableRunspaces(id, 1)); !errors.Is(err, ErrNotOpen) || next.writeBuf.Len() != 0 {
			t.Fatal("terminal pool sent a message")
		}
	})
}

func TestReplacementTransportPreservesReassemblyLimit(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	defer p.cancel()
	if err := p.SetMaxReassembledBytes(48); err != nil {
		t.Fatal(err)
	}
	p.ResumeOpened()
	if err := p.Disconnect(); err != nil {
		t.Fatal(err)
	}
	next := newMockTransport()
	p.SetTransport(next)
	p.ResumeOpened()
	queuePoolData(t, next, p, messages.MessageTypeUserEvent, "<S>too large</S>")
	if _, err := p.receiveMessage(t.Context()); !errors.Is(err, fragments.ErrInvalidFragment) {
		t.Fatalf("replacement stream ignored reassembly limit: %v", err)
	}
}

type delayedDispatchLogger struct {
	entered chan struct{}
	resume  chan struct{}
}

func (l delayedDispatchLogger) Printf(format string, _ ...any) {
	if strings.HasPrefix(format, "[dispatch]") {
		close(l.entered)
		<-l.resume
	}
}

func TestDisconnectDropsDelayedDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newMockTransport()
		p := New(tr, uuid.New())
		defer p.cancel()
		logger := delayedDispatchLogger{make(chan struct{}), make(chan struct{})}
		if err := p.SetLogger(logger); err != nil {
			t.Fatal(err)
		}
		queuePoolData(t, tr, p, messages.MessageTypeUserEvent, "<S>old stream</S>")
		events := p.UserEvents()
		p.ResumeOpened()
		p.StartDispatchLoop()
		<-logger.entered
		if err := p.Disconnect(); err != nil {
			t.Fatal(err)
		}
		if _, open := <-events; open {
			t.Fatal("event subscription survived disconnect")
		}
		p.SetTransport(quietConnectTransport{})
		p.ResumeOpened()
		resumed := p.UserEvents()
		p.StartDispatchLoop()
		close(logger.resume)
		synctest.Wait()
		if events == resumed || len(resumed) != 0 || p.State() != StateOpened {
			t.Fatal("detached reader delivered a stale event to the resumed pool")
		}
		event := &messages.Message{Type: messages.MessageTypeUserEvent, RunspaceID: p.ID()}
		p.deliverUserEvent(t.Context(), event)
		if <-resumed != event {
			t.Fatal("new attachment lost its event")
		}
	})
}

func TestPoolScope(t *testing.T) {
	first := New(newMockTransport(), uuid.New())
	second := New(newMockTransport(), uuid.New())
	defer second.cancel()
	id := uuid.New()
	for _, p := range []*Pool{first, second} {
		p.ResumeOpened()
		if err := p.AdoptPipeline(pipeline.NewWithID(p, p.ID(), id)); err != nil {
			t.Fatal(err)
		}
	}
	first.Fail(io.ErrUnexpectedEOF)
	if _, found := first.Pipeline(id); found {
		t.Fatal("failed pool retained its pipeline")
	}
	active, found := second.Pipeline(id)
	if !found || active.State() != pipeline.StateRunning {
		t.Fatal("closing one pool affected another pool's pipeline with the same ID")
	}
}
