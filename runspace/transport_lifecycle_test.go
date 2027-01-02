package runspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/outofproc"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

func TestOpenDispatchesWhileLifecycleHookRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer func() {
		_ = client.Close()
		_ = server.Close()
	}()
	pool := New(client, uuid.New())
	hookResult := make(chan error, 1)
	pool.SetSecurityEventCallback(func(_ string, details map[string]any) {
		if details["subtype"] == "open" {
			hookResult <- invokeFromOpenHook(ctx, pool)
		}
	})
	peerResult := make(chan error, 1)
	go func() { peerResult <- serveOpeningWithCommand(server, pool.ID()) }()

	if err := pool.Open(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-hookResult:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("Open returned before its lifecycle hook")
	}
	select {
	case err := <-peerResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := pool.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func invokeFromOpenHook(ctx context.Context, pool *Pool) error {
	pl, err := pool.CreatePipeline("1")
	if err != nil {
		return err
	}
	if err := pl.Invoke(ctx); err != nil {
		return err
	}
	select {
	case <-pl.Done():
		return pl.Wait()
	case <-ctx.Done():
		return fmt.Errorf("open hook could not receive pipeline completion: %w", ctx.Err())
	}
}

func serveOpeningWithCommand(conn net.Conn, poolID uuid.UUID) error {
	assembler := fragments.NewOrderedAssembler(0)
	read := func(kind messages.MessageType) (*messages.Message, error) {
		msg, err := readMessage(conn, assembler)
		if err == nil && msg.Type != kind {
			return nil, fmt.Errorf("opening peer received type %v, want %v", msg.Type, kind)
		}
		return msg, err
	}
	if _, err := read(messages.MessageTypeSessionCapability); err != nil {
		return err
	}
	capability := &messages.Message{
		Destination: messages.DestinationClient,
		Type:        messages.MessageTypeSessionCapability,
		Data:        []byte(`<Obj RefId="0"><MS><S N="protocolversion">2.3</S></MS></Obj>`),
	}
	if err := sendPeerMessages(conn, capability); err != nil {
		return err
	}
	if _, err := read(messages.MessageTypeInitRunspacePool); err != nil {
		return err
	}
	opened := messages.NewRunspacePoolStateMessage(poolID, messages.RunspacePoolStateOpened, []byte(`<I32>2</I32>`))
	if err := sendPeerMessages(conn, opened); err != nil {
		return err
	}
	command, err := read(messages.MessageTypeCreatePipeline)
	if err != nil {
		return err
	}
	return sendPeerMessages(conn, messages.NewPipelineState(
		poolID, command.PipelineID, messages.PipelineStateCompleted, []byte(`<I32>4</I32>`),
	))
}

type remoteCloseTransport struct {
	*mockTransport
	started chan uuid.UUID
	result  chan error
}

func (tr *remoteCloseTransport) CloseRunspace(ctx context.Context, id uuid.UUID) error {
	tr.started <- id
	select {
	case err := <-tr.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPoolCloseCompletesHooksAndPreservesFailure(t *testing.T) {
	const dispatchFailure = "concurrent transport failure"
	for _, name := range []string{"remote close", dispatchFailure} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tr := &remoteCloseTransport{newMockTransport(), make(chan uuid.UUID), make(chan error, 1)}
				pool := New(tr, uuid.New())
				securityStates := make(chan State, 2)
				pool.SetSecurityEventCallback(func(string, map[string]any) { securityStates <- pool.State() })
				pool.ResumeOpened()
				if got := <-securityStates; got != StateOpened {
					t.Fatalf("open hook observed %s", got)
				}
				pl, err := pool.CreatePipeline("Get-Date")
				if err != nil {
					t.Fatal(err)
				}
				hookStates := make(chan State, 2)
				pl.OnDone(func() { hookStates <- pool.State() })
				closed := make(chan error, 1)
				go func() { closed <- pool.Close(t.Context()) }()
				select {
				case id := <-tr.started:
					if id != pool.ID() {
						t.Fatalf("closed pool ID %v, want %v", id, pool.ID())
					}
				case err := <-closed:
					t.Fatalf("Close returned before the transport operation: %v", err)
				}
				failure := io.ErrClosedPipe
				if name == dispatchFailure {
					pool.Fail(failure)
				} else {
					tr.result <- failure
				}
				if err := <-closed; !errors.Is(err, failure) {
					t.Fatalf("Close error = %v, want %v", err, failure)
				}
				if pl.State() != pipeline.StateFailed || !errors.Is(pl.Wait(), failure) {
					t.Fatalf("pipeline state = %s, error = %v", pl.State(), pl.Wait())
				}
				assertTerminalNotification(t, hookStates, StateBroken)
				assertTerminalNotification(t, securityStates, StateBroken)
				if tr.writeBuf.Len() != 0 || len(pool.GetActivePipelineIDs()) != 0 {
					t.Fatal("Close sent a PSRP payload or left pipelines registered")
				}
			})
		})
	}
}

func assertTerminalNotification(t *testing.T, states <-chan State, want State) {
	t.Helper()
	if got := <-states; got != want {
		t.Errorf("terminal hook observed %s, want %s", got, want)
	}
	select {
	case got := <-states:
		t.Errorf("unexpected repeat notification: %s", got)
	default:
	}
}

func TestPoolClosedNoticePrecedesAcknowledgment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &remoteCloseTransport{newMockTransport(), make(chan uuid.UUID), make(chan error, 1)}
		pool := New(tr, uuid.New())
		pool.ResumeOpened()
		closed := make(chan error, 1)
		go func() { closed <- pool.Close(t.Context()) }()
		<-tr.started
		// Feed the wire values independently of the Go constants (MS-PSRP 2.2.3.4).
		msg := &messages.Message{
			Destination: messages.DestinationClient,
			Type:        messages.MessageTypeRunspacePoolState,
			RunspaceID:  pool.ID(),
			Data:        []byte(`<Obj RefId="0"><MS><I32 N="RunspaceState">4</I32></MS></Obj>`),
		}
		if stop, err := pool.dispatchPoolMessage(pool.ctx, msg); err != nil || stop {
			t.Fatalf("Closing stopped dispatch: stop=%v err=%v", stop, err)
		}
		msg.Data = []byte(`<Obj RefId="0"><MS><I32 N="RunspaceState">3</I32></MS></Obj>`)
		if err := tr.queueMessage(msg); err != nil {
			t.Fatal(err)
		}
		pool.dispatchLoop(pool.ctx)
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close returned before transport acknowledgment: %v", err)
		default:
		}
		tr.result <- nil
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}

type gatedCloseAdapter struct {
	*outofproc.Adapter
	dispatchDone <-chan struct{}
}

func (tr gatedCloseAdapter) CloseRunspace(ctx context.Context, id uuid.UUID) error {
	err := tr.Adapter.CloseRunspace(ctx, id)
	// Make the receive-loop exit happen before the close owner publishes
	// the result. The adapter has already resolved the real wire exchange.
	select {
	case <-tr.dispatchDone:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func TestPoolCloseOwnsEOFAtAcknowledgmentBoundary(t *testing.T) {
	for _, tt := range []struct {
		name string
		ack  bool
		want error
	}{{"before acknowledgment", false, io.EOF}, {"after acknowledgment", true, nil}} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			client, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			id := uuid.New()
			adapter := outofproc.NewAdapter(outofproc.NewTransportWithOwnedReader(client, client), id)
			defer func() { _ = adapter.Close() }()
			dispatchDone := make(chan struct{})
			pool := New(gatedCloseAdapter{adapter, dispatchDone}, id)
			pool.ResumeOpened()
			go func() {
				defer close(dispatchDone)
				pool.dispatchLoop(pool.ctx)
			}()
			peerResult := make(chan error, 1)
			go func() {
				defer func() { _ = peer.Close() }()
				peerResult <- receiveCloseRequest(peer, tt.ack)
			}()
			wantState := StateBroken
			if tt.ack {
				wantState = StateClosed
			}
			if err := pool.Close(ctx); !errors.Is(err, tt.want) || pool.State() != wantState {
				t.Fatalf("Close = %v, state = %s, want %v and %s", err, pool.State(), tt.want, wantState)
			}
			select {
			case err := <-peerResult:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func receiveCloseRequest(peer net.Conn, acknowledge bool) error {
	server := outofproc.NewTransportFromReadWriter(peer)
	packet, err := server.ReceivePacket()
	if err != nil {
		return err
	}
	if packet.Type != outofproc.PacketTypeClose || packet.PSGuid != uuid.Nil {
		return fmt.Errorf("expected a runspace close request, received %+v", packet)
	}
	if acknowledge {
		return server.SendCloseAck(uuid.Nil)
	}
	return nil
}

type failingConnectTransport struct{}

func (failingConnectTransport) Read([]byte) (int, error) { return 0, io.EOF }

func (failingConnectTransport) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestConnectWriteFailureExitsWithoutDispatcher(t *testing.T) {
	pool := New(failingConnectTransport{}, uuid.New())
	if err := pool.Connect(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Connect = %v, want %v", err, io.ErrClosedPipe)
	}
	if pool.State() != StateBroken || pool.cancelDispatch != nil {
		t.Fatalf("failed Connect left state %s and dispatch=%t", pool.State(), pool.cancelDispatch != nil)
	}
	if err := pool.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

type enteringConn struct {
	net.Conn
	entered chan struct{}
	reading bool
}

func (c enteringConn) Read(data []byte) (int, error) {
	if c.reading {
		close(c.entered)
	}
	return c.Conn.Read(data)
}

func (c enteringConn) Write(data []byte) (int, error) {
	if !c.reading {
		close(c.entered)
	}
	return c.Conn.Write(data)
}

func TestPoolLifetimeInterruptsOpenIO(t *testing.T) {
	for _, tt := range []struct {
		name    string
		reading bool
	}{{"read", true}, {"write", false}} {
		t.Run(tt.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() {
				_ = client.Close()
				_ = server.Close()
			}()
			tr := enteringConn{client, make(chan struct{}), tt.reading}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			pool := NewWithContext(parent, tr, uuid.New())
			pool.SkipHandshakeSend = tt.reading
			result := make(chan error, 1)
			go func() { result <- pool.Open(t.Context()) }()
			<-tr.entered
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Open = %v, want context canceled", err)
				}
			case <-time.After(time.Second):
				t.Fatal("pool parent did not interrupt pending I/O")
			}
			if pool.State() != StateBroken {
				t.Fatalf("canceled Open published %s", pool.State())
			}
		})
	}
}

func TestOpenRejectsInvalidStateIdentity(t *testing.T) {
	const (
		foreignPool      = "foreign pool"
		wrongDestination = "wrong destination"
		pipelineScope    = "pipeline scope"
	)
	for _, name := range []string{foreignPool, wrongDestination, pipelineScope} {
		t.Run(name, func(t *testing.T) {
			tr := newMockTransport()
			p := New(tr, uuid.New())
			p.SkipHandshakeSend = true
			opened := messages.NewRunspacePoolStateMessage(p.ID(), messages.RunspacePoolStateOpened, []byte(`<I32>2</I32>`))
			switch name {
			case foreignPool:
				opened.RunspaceID = uuid.New()
			case wrongDestination:
				opened.Destination = messages.DestinationServer
			case pipelineScope:
				opened.PipelineID = uuid.New()
			}
			capability := &messages.Message{
				Destination: messages.DestinationClient,
				Type:        messages.MessageTypeSessionCapability,
				Data:        []byte(`<Obj RefId="0"><MS><S N="protocolversion">2.3</S></MS></Obj>`),
			}
			for _, msg := range []*messages.Message{capability, opened} {
				if err := tr.queueMessage(msg); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Open(t.Context()); !errors.Is(err, ErrProtocolViolation) || p.State() != StateBroken {
				t.Fatalf("Open = %v with state %s", err, p.State())
			}
		})
	}
}

func TestPoolUserEvents(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	event := &messages.Message{Destination: messages.DestinationClient, Type: messages.MessageTypeUserEvent, RunspaceID: p.ID()}
	send := func() {
		t.Helper()
		if stop, err := p.dispatchPoolMessage(t.Context(), event); stop || err != nil {
			t.Fatalf("dispatch: stop=%t err=%v", stop, err)
		}
	}
	events := p.UserEvents()
	send()
	if len(events) != 0 {
		t.Fatal("event delivered before Open")
	}
	p.ResumeOpened()
	for i := 0; i <= cap(events); i++ {
		send()
	}
	if p.UserEvents() != events || len(events) != cap(events) {
		t.Fatal("missing events or duplicate subscription")
	}
	p.cleanup(StateClosed, nil)
	for got := range events {
		if got != event {
			t.Fatal("event was modified")
		}
	}
	send()
}

func TestUserEventsAfterTermination(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	p.cleanup(StateClosed, nil)
	select {
	case _, ok := <-p.UserEvents():
		if ok {
			t.Fatal("unexpected event")
		}
	default:
		t.Fatal("subscription remained open")
	}
}

func TestPoolTargetedPipelineState(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	p.ResumeOpened()
	defer p.cleanup(StateClosed, nil)
	msg := messages.NewPipelineState(p.ID(), uuid.Nil, messages.PipelineStateFailed, nil)
	if err := p.validateIncomingIdentity(msg); err != nil {
		t.Fatal(err)
	}
	if stop, err := p.dispatchPoolMessage(t.Context(), msg); err != nil || stop || p.State() != StateOpened {
		t.Fatalf("pool-targeted state: stop=%t err=%v state=%s", stop, err, p.State())
	}
	msg.Type = messages.MessageTypePipelineOutput
	if !errors.Is(p.validateIncomingIdentity(msg), ErrProtocolViolation) {
		t.Fatal("accepted output without a pipeline ID")
	}
	msg.Type, msg.RunspaceID = messages.MessageTypePipelineState, uuid.New()
	if !errors.Is(p.validateIncomingIdentity(msg), ErrProtocolViolation) {
		t.Fatal("accepted another pool's state message")
	}
}

func TestSessionKeyAcceptsZeroPoolID(t *testing.T) {
	p := New(newMockTransport(), uuid.New())
	for _, kind := range []messages.MessageType{messages.MessageTypePublicKeyRequest, messages.MessageTypeEncryptedSessionKey} {
		msg := &messages.Message{Type: kind, Destination: messages.DestinationClient}
		if err := p.validateIncomingIdentity(msg); err != nil {
			t.Fatal(err)
		}
		msg.RunspaceID = uuid.New()
		if err := p.validateIncomingIdentity(msg); !errors.Is(err, ErrProtocolViolation) {
			t.Fatalf("foreign session key message accepted: %v", err)
		}
	}
}
