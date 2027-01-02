package runspace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

func TestConnectResponseRequiresCompleteNegotiation(t *testing.T) {
	id := uuid.New()
	setup := func(kind messages.MessageType, payload string) *messages.Message {
		return &messages.Message{Destination: messages.DestinationClient, RunspaceID: id, Type: kind, Data: []byte(payload)}
	}
	capability := setup(messages.MessageTypeSessionCapability,
		`<Obj RefId="0"><MS><Version N="protocolversion">2.3</Version><Version N="PSVersion">5.1</Version></MS></Obj>`)
	capability.RunspaceID = uuid.Nil
	foreign := *capability
	foreign.RunspaceID = uuid.New()
	initData := setup(messages.MessageTypeRunspacePoolInitData,
		`<Obj RefId="0"><MS><I32 N="MinRunspaces">1</I32><I32 N="MaxRunspaces">4</I32></MS></Obj>`)
	opened := setup(messages.MessageTypeRunspacePoolState, `<I32>2</I32>`)
	broken := setup(messages.MessageTypeRunspacePoolState, `<I32>5</I32>`)
	invalidState := setup(messages.MessageTypeRunspacePoolState, `<Obj RefId="0"><MS><I32 N="Other">2</I32></MS></Obj>`)
	for _, tt := range []struct {
		name    string
		msgs    []*messages.Message
		trim    int
		wantErr bool
	}{
		{name: "initialization", msgs: []*messages.Message{capability, initData}},
		{name: "opened without initialization", msgs: []*messages.Message{capability, opened}, wantErr: true},
		{name: "foreign capability", msgs: []*messages.Message{&foreign, initData}, wantErr: true},
		{name: "duplicate capability", msgs: []*messages.Message{capability, capability, initData}, wantErr: true},
		{name: "duplicate initialization", msgs: []*messages.Message{capability, initData, initData}, wantErr: true},
		{name: "empty", wantErr: true},
		{name: "no capability", msgs: []*messages.Message{broken}, wantErr: true},
		{name: "no initialization", msgs: []*messages.Message{capability}, wantErr: true},
		{name: "broken after valid init", msgs: []*messages.Message{capability, initData, broken}, wantErr: true},
		{name: "unrecognized state", msgs: []*messages.Message{capability, invalidState}, wantErr: true},
		{name: "truncated", msgs: []*messages.Message{capability, initData}, trim: 1, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			transport := newMockTransport()
			for _, msg := range tt.msgs {
				if err := transport.queueMessage(msg); err != nil {
					t.Fatal(err)
				}
			}
			data := transport.readBuf.Bytes()
			pool := New(transport, id)
			err := pool.ProcessConnectResponse(data[:len(data)-tt.trim])
			if tt.wantErr {
				if err == nil || pool.State() == StateOpened {
					t.Fatalf("invalid handshake opened the pool: state=%s, error=%v", pool.State(), err)
				}
				return
			}
			if err != nil || pool.State() != StateOpened {
				t.Fatalf("valid handshake did not open the pool: state=%s, error=%v", pool.State(), err)
			}
		})
	}
}

func TestDuplicateSessionCapability(t *testing.T) {
	for _, afterOpen := range []bool{false, true} {
		tr := newMockTransport()
		pool := New(tr, uuid.New())
		capability := &messages.Message{
			Type: messages.MessageTypeSessionCapability, Destination: messages.DestinationClient,
			Data: []byte(`<Obj RefId="0"><MS><Version N="protocolversion">2.3</Version></MS></Obj>`),
		}
		opened := messages.NewRunspacePoolStateMessage(pool.ID(), messages.RunspacePoolStateOpened, []byte(`<I32>2</I32>`))
		sequence := []*messages.Message{capability, capability, opened}
		if afterOpen {
			sequence[1], sequence[2] = opened, capability
		}
		for _, msg := range sequence {
			if err := tr.queueMessage(msg); err != nil {
				t.Fatal(err)
			}
		}
		err := pool.Open(t.Context())
		if afterOpen {
			if err != nil {
				t.Fatal(err)
			}
			<-pool.doneCh
			err = pool.cleanupError
		}
		if !errors.Is(err, ErrProtocolViolation) || pool.State() != StateBroken {
			t.Fatalf("duplicate capability afterOpen=%v: state=%s, err=%v", afterOpen, pool.State(), err)
		}
	}
}

func TestPoolObjectIDsAndFragmentSizeAcrossCommandAndInput(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())
	if _, err := pool.GetHandshakeFragments(); err != nil {
		t.Fatal(err)
	}
	pool.ResumeOpened()
	pl, err := pool.CreatePipeline(strings.Repeat("a", 80<<10))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pl.Cancel)
	command, err := pool.GetCreatePipelineFragments(pl)
	if err != nil {
		t.Fatal(err)
	}
	if len(command) < 2 {
		t.Fatalf("oversized command yielded %d fragments", len(command))
	}
	pool.SetMessageID(2) // Restoring stale state must not rewind the allocator.
	pl.SkipInvokeSend()
	if err := pl.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pl.SendInput(t.Context(), make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	all := append(bytes.Join(command, nil), transport.writeBuf.Bytes()...)
	reader := bytes.NewReader(all)
	assembler := fragments.NewOrderedAssembler(0)
	types := []messages.MessageType{messages.MessageTypeCreatePipeline, messages.MessageTypePipelineInput}
	for _, expected := range types {
		firstOffset := len(all) - reader.Len()
		msg, err := readMessage(reader, assembler)
		if err != nil || msg.Type != expected {
			t.Fatalf("unexpected message after reassembly: %v, %v", msg, err)
		}
		mustHaveID := uint64(3)
		if expected == messages.MessageTypePipelineInput {
			mustHaveID++
		}
		object, err := fragments.Decode(all[firstOffset:])
		if err != nil {
			t.Fatal(err)
		}
		if object.ObjectID != mustHaveID || len(object.Data) != fragments.MaxBlobSize {
			t.Fatalf("object ID = %d, blob length = %d", object.ObjectID, len(object.Data))
		}
		object.Release()
	}
}

type failedCommandTransport struct{ *mockTransport }

func (*failedCommandTransport) SendCommand(uuid.UUID) error { return io.ErrClosedPipe }

func TestPipelineRegistryRollsBackAndRemovesTerminalPipeline(t *testing.T) {
	pool := New(&failedCommandTransport{newMockTransport()}, uuid.New())
	pool.ResumeOpened()
	for range 20 {
		if _, err := pool.CreatePipeline("Get-Date"); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("create returned %v", err)
		}
	}
	if ids := pool.GetActivePipelineIDs(); len(ids) != 0 {
		t.Fatalf("failed setup left registered pipelines: %v", ids)
	}
	adopted := pipeline.NewWithID(pool, pool.ID(), uuid.New())
	if err := pool.AdoptPipeline(adopted); err != nil {
		t.Fatal(err)
	}
	if found, ok := pool.Pipeline(adopted.ID()); !ok || found != adopted {
		t.Fatal("adopted pipeline missing from registry")
	}
	adopted.Cancel()
	if len(pool.GetActivePipelineIDs()) != 0 || !errors.Is(adopted.Wait(), context.Canceled) {
		t.Fatal("cancel did not finish and unregister the adopted pipeline")
	}
}

type hostReplyTransport struct {
	*mockTransport
	targets   []uuid.UUID
	fragments []int
}

func (tr *hostReplyTransport) SendHostResponse(_ context.Context, id uuid.UUID, parts [][]byte) error {
	tr.targets = append(tr.targets, id)
	tr.fragments = append(tr.fragments, len(parts))
	return nil
}

func (tr *hostReplyTransport) SendPipelineDataBatchContext(context.Context, uuid.UUID, [][]byte) error {
	return errors.New("mixed host responses batched as regular input")
}

func TestHostResponseRouting(t *testing.T) {
	tr := &hostReplyTransport{mockTransport: newMockTransport()}
	poolID, pipelineID := uuid.New(), uuid.New()
	pool := New(tr, poolID)
	if err := pool.SendMessage(t.Context(), messages.NewRunspaceHostResponse(poolID, nil)); err != nil {
		t.Fatal(err)
	}
	input := messages.NewPipelineInput(poolID, pipelineID, []byte("<Nil/>"))
	reply := messages.NewPipelineHostResponse(poolID, pipelineID, make([]byte, fragments.MaxBlobSize))
	if err := pool.SendMessages(t.Context(), []*messages.Message{input, reply}); err != nil {
		t.Fatal(err)
	}
	if len(tr.targets) != 2 || tr.targets[0] != uuid.Nil || tr.targets[1] != pipelineID {
		t.Fatalf("host reply targets = %v, want pool then pipeline %s", tr.targets, pipelineID)
	}
	if tr.fragments[0] != 1 || tr.fragments[1] != 2 {
		t.Fatalf("host reply fragment counts = %v, want [1 2]", tr.fragments)
	}
	regular, err := fragments.Read(tr.writeBuf)
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Release()
	want, err := input.Encode()
	if err != nil || !bytes.Equal(regular.Data, want) || tr.writeBuf.Len() != 0 {
		t.Fatalf("expected only the input on the regular stream: %v", err)
	}
}

type contextSendTransport struct {
	*mockTransport
	started chan bool
}

func (t *contextSendTransport) SendPipelineDataContext(ctx context.Context, _ uuid.UUID, _ []byte) error {
	t.started <- false
	<-ctx.Done()
	return ctx.Err()
}

func (t *contextSendTransport) SendPipelineDataBatchContext(ctx context.Context, _ uuid.UUID, _ [][]byte) error {
	t.started <- true
	<-ctx.Done()
	return ctx.Err()
}

func TestOperationContextCancelsSingleAndBatchSends(t *testing.T) {
	transport := &contextSendTransport{mockTransport: newMockTransport(), started: make(chan bool, 1)}
	pool := New(transport, uuid.New())
	pool.ResumeOpened()
	pl, err := pool.CreatePipeline("test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pl.Cancel)
	pl.SkipInvokeSend()
	if err := pl.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, batch := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			if batch {
				result <- pl.SendInputBatch(ctx, []any{"one", "two"})
			} else {
				result <- pl.CloseInput(ctx)
			}
		}()
		select {
		case actualBatch := <-transport.started:
			if actualBatch != batch {
				t.Fatalf("batch = %v, want %v", actualBatch, batch)
			}
		case <-time.After(time.Second):
			t.Fatal("context-aware send did not start")
		}
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("send returned %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("send did not cancel")
		}
	}
}

func TestCreateXMLRequiresCapability(t *testing.T) {
	for _, provide := range []bool{false, true} {
		id := uuid.New()
		tr := newMockTransport()
		if provide {
			err := tr.queueMessage(&messages.Message{Destination: messages.DestinationClient, RunspaceID: id, Type: messages.MessageTypeSessionCapability, Data: []byte(`<Obj RefId="0"><MS><Version N="protocolversion">2.3</Version></MS></Obj>`)})
			if err != nil {
				t.Fatal(err)
			}
		}
		err := tr.queueMessage(&messages.Message{Destination: messages.DestinationClient, RunspaceID: id, Type: messages.MessageTypeRunspacePoolState, Data: []byte(`<I32>2</I32>`)})
		if err != nil {
			t.Fatal(err)
		}
		pool := New(tr, id)
		pool.SkipHandshakeSend = true
		err = pool.Open(t.Context())
		if (err == nil) != provide || (pool.State() == StateOpened) != provide {
			t.Fatalf("capability=%v, state=%v, err=%v", provide, pool.State(), err)
		}
	}
}

func TestReattachReceivesApplicationPrivateData(t *testing.T) {
	for _, kind := range []messages.MessageType{messages.MessageTypeApplicationPrivate, messages.MessageTypeRunspacePoolState} {
		id := uuid.New()
		tr := newMockTransport()
		if err := tr.queueMessage(&messages.Message{Destination: messages.DestinationClient, RunspaceID: id, Type: kind, Data: []byte("<S>opaque</S>")}); err != nil {
			t.Fatal(err)
		}
		pool := New(tr, id)
		pool.ResumeOpened()
		data, err := pool.ReceiveApplicationPrivateData(t.Context())
		if kind == messages.MessageTypeApplicationPrivate {
			if err != nil || string(data) != "<S>opaque</S>" {
				t.Fatalf("data=%q, err=%v", data, err)
			}
		} else if !errors.Is(err, ErrProtocolViolation) {
			t.Fatalf("unexpected message succeeded: %v", err)
		}
	}
}
