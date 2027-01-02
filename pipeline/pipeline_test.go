package pipeline

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// mockTransport is a mock implementation of Transport for testing.
type mockTransport struct {
	mu        sync.Mutex
	sent      []*messages.Message
	err       error
	signaled  []uuid.UUID
	signalErr error
}

func (m *mockTransport) SendMessage(_ context.Context, msg *messages.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *mockTransport) SendMessages(_ context.Context, msgs []*messages.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msgs...)
	return nil
}

func (m *mockTransport) GetSent() []*messages.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return nil
	}
	sent := make([]*messages.Message, len(m.sent))
	copy(sent, m.sent)
	return sent
}

func (m *mockTransport) SignalPipeline(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.signaled = append(m.signaled, id)
	return m.signalErr
}

func (m *mockTransport) Host() host.Host {
	return host.NewNullHost()
}

type blockedSignalTransport struct {
	mockTransport
	ack chan struct{}
}

func (m *blockedSignalTransport) SignalPipeline(ctx context.Context, id uuid.UUID) error {
	select {
	case <-m.ack:
		return m.mockTransport.SignalPipeline(ctx, id)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestUnexpectedMessageDuringStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &blockedSignalTransport{ack: make(chan struct{})}
		p := NewWithID(transport, uuid.New(), uuid.New())
		defer p.Cancel()
		msg := &messages.Message{Type: messages.MessageTypePipelineInput, PipelineID: p.ID()}
		if err := p.HandleMessage(msg); err != nil || p.State() != StateStopping {
			t.Fatalf("pending signal: %v, %s", err, p.State())
		}
		synctest.Wait()
		if err := p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
		close(transport.ack)
		synctest.Wait()
		if len(transport.signaled) != 1 || p.State() != StateStopped || p.Wait() == nil {
			t.Fatalf("state=%s, signals=%v", p.State(), transport.signaled)
		}
	})
}

func TestPipelineIncomingStateGuard(t *testing.T) {
	p := New(&mockTransport{}, uuid.New(), "1")
	defer p.Cancel()
	output := &messages.Message{Type: messages.MessageTypePipelineOutput, PipelineID: p.ID()}
	hostCall := &messages.Message{Type: messages.MessageTypePipelineHostCall, PipelineID: p.ID()}
	for _, msg := range []*messages.Message{output, hostCall} {
		if err := p.HandleMessage(msg); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("before invocation, type %v returned %v", msg.Type, err)
		}
	}
	if err := p.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.HandleMessage(output); err != nil {
		t.Fatal(err)
	}
	stopping := messages.NewPipelineState(p.runspaceID, p.ID(), messages.PipelineStateStopping, nil)
	stopped := messages.NewPipelineState(p.runspaceID, p.ID(), messages.PipelineStateStopped, nil)
	for _, msg := range []*messages.Message{stopping, output, hostCall, stopped} {
		if err := p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	if p.State() != StateStopped || len(p.Output()) != 1 || <-p.Output() != output {
		t.Fatal("stop must retain prior output, ignore later data and accept the terminal state")
	}
}

func TestUnexpectedPipelineMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &mockTransport{}
		p := NewWithID(transport, uuid.New(), uuid.New())
		defer p.Cancel()
		msg := &messages.Message{Type: 0x0004FFFF, PipelineID: p.ID()}
		for range 2 {
			if err := p.HandleMessage(msg); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if p.State() != StateStopped || p.Wait() == nil {
			t.Fatalf("unexpected message left pipeline in %s without reporting the cause", p.State())
		}
		if len(transport.signaled) != 1 || transport.signaled[0] != p.ID() {
			t.Fatalf("signals = %v, want one for %v", transport.signaled, p.ID())
		}
	})
}

func TestPipeline_Invoke(t *testing.T) {
	tr := &mockTransport{}
	p := New(tr, uuid.New(), "Get-Process")
	if got := p.State(); got != StateNotStarted {
		t.Fatalf("initial state = %v, want NotStarted", got)
	}
	if err := p.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := p.State(); got != StateRunning {
		t.Errorf("state = %v, want Running", got)
	}
	sent := tr.GetSent()
	if len(sent) != 1 || sent[0].Type != messages.MessageTypeCreatePipeline || sent[0].PipelineID != p.ID() {
		t.Fatalf("expected one CREATE_PIPELINE for %v, got %v", p.ID(), sent)
	}
}

func TestPipeline_InvokeTransportFailure(t *testing.T) {
	cause := errors.New("network error")
	p := New(&mockTransport{err: cause}, uuid.New(), "Get-Process")
	if err := p.Invoke(t.Context()); !errors.Is(err, cause) {
		t.Fatalf("Invoke returned %v, want %v", err, cause)
	}
	if got := p.State(); got != StateFailed {
		t.Fatalf("state = %v, want Failed", got)
	}
	if err := p.Wait(); !errors.Is(err, cause) {
		t.Errorf("Wait returned %v, want %v", err, cause)
	}
}

func TestPipeline_HandleMessage_Output(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "test")

	// Transition to Running
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.Invoke(ctx)

	// Simulate output message
	outMsg := &messages.Message{
		Type:       messages.MessageTypePipelineOutput,
		PipelineID: p.ID(),
		Data:       []byte("output data"),
	}

	err := p.HandleMessage(outMsg)
	if err != nil {
		t.Fatalf("HandleMessage failed: %v", err)
	}

	// Check output channel
	select {
	case received := <-p.Output():
		if received != outMsg {
			t.Error("received wrong message")
		}
	case <-time.After(500 * time.Millisecond): // Reduced timeout
		t.Error("timeout waiting for output")
	}
}

func TestPipeline_Completion(t *testing.T) {
	p := New(&mockTransport{}, uuid.New(), "test")
	defer p.Cancel()
	if err := p.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Older callers can supply a bare Int32 instead of a state object.
	msg := messages.NewPipelineState(p.runspaceID, p.ID(), messages.PipelineStateCompleted, []byte("<I32>4</I32>"))
	if err := p.HandleMessage(msg); err != nil {
		t.Fatal(err)
	}
	if p.State() != StateCompleted {
		t.Fatalf("state = %v, want Completed", p.State())
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("completion signal missing")
	}
}

func TestPipeline_Stop(t *testing.T) {
	signalErr := errors.New("signal write failed")
	for _, tc := range []struct {
		name      string
		signalErr error
		state     State
	}{
		{"confirmed", nil, StateStopped},
		{"failed", signalErr, StateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &mockTransport{signalErr: tc.signalErr}
			p := New(transport, uuid.New(), "test")
			if err := p.Invoke(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := p.Stop(t.Context()); !errors.Is(err, tc.signalErr) {
				t.Fatalf("Stop = %v, want %v", err, tc.signalErr)
			}
			if got := p.State(); got != tc.state {
				t.Errorf("state = %s, want %s", got, tc.state)
			}
			select {
			case <-p.Done():
				if err := p.Wait(); !errors.Is(err, tc.signalErr) {
					t.Errorf("Wait = %v, want %v", err, tc.signalErr)
				}
			default:
				t.Fatal("Stop left the pipeline unfinished")
			}
			if len(transport.signaled) != 1 || transport.signaled[0] != p.ID() {
				t.Fatalf("transport signals = %v, want [%v]", transport.signaled, p.ID())
			}
			if sent := transport.GetSent(); len(sent) != 1 || sent[0].Type != messages.MessageTypeCreatePipeline {
				t.Fatalf("unexpected PSRP messages after Stop: %v", sent)
			}
		})
	}
}

func TestPipeline_Input(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "test")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.Invoke(ctx)

	// Send Input
	inputData := "some input"
	err := p.SendInput(ctx, inputData)
	if err != nil {
		t.Fatalf("SendInput failed: %v", err)
	}

	// Verify PIPELINE_INPUT message
	sent := transport.GetSent()
	if len(sent) < 2 {
		t.Fatalf("expected input message to be sent")
	}
	msg := sent[1]
	if msg.Type != messages.MessageTypePipelineInput {
		t.Errorf("expected PipelineInput message, got %v", msg.Type)
	}

	// Close Input
	err = p.CloseInput(ctx)
	if err != nil {
		t.Fatalf("CloseInput failed: %v", err)
	}

	// Verify END_OF_PIPELINE_INPUT message
	sent = transport.GetSent()
	if len(sent) < 3 {
		t.Fatalf("expected end of input message to be sent")
	}
	msgEnd := sent[2]
	if msgEnd.Type != messages.MessageTypeEndOfPipelineInput {
		t.Errorf("expected EndOfPipelineInput message, got %v", msgEnd.Type)
	}
}

// Exercise all PSInvocationState values using the PIPELINE_STATE wire layout.
func TestPipeline_StateTransitions(t *testing.T) {
	for _, tc := range []struct {
		wire     messages.PipelineState
		want     State
		terminal bool
	}{
		{0, StateNotStarted, false},
		{1, StateRunning, false},
		{2, StateStopping, false},
		{3, StateStopped, true},
		{4, StateCompleted, true},
		{5, StateFailed, true},
		{6, StateDisconnected, true},
	} {
		t.Run(tc.want.String(), func(t *testing.T) {
			p := NewWithID(&mockTransport{}, uuid.New(), uuid.New())
			defer p.Cancel()
			msg := messages.NewPipelineState(p.runspaceID, p.ID(), tc.wire, nil)
			if err := p.HandleMessage(msg); err != nil {
				t.Fatal(err)
			}
			if got := p.State(); got != tc.want {
				t.Fatalf("wire state %d became %v, want %v", tc.wire, got, tc.want)
			}
			select {
			case <-p.Done():
				if !tc.terminal {
					t.Fatal("pipeline finished on a nonterminal state")
				}
				if err := p.Wait(); (err != nil) != (tc.want == StateFailed) {
					t.Errorf("Wait returned %v for %v", err, tc.want)
				}
			default:
				if tc.terminal {
					t.Fatal("pipeline did not finish on a terminal state")
				}
			}
		})
	}
}

// TestPipeline_StateString verifies that all State values have proper string representations.
func TestPipeline_StateString(t *testing.T) {
	tests := []struct {
		state    State
		expected string
	}{
		{StateNotStarted, "NotStarted"},
		{StateRunning, "Running"},
		{StateStopping, "Stopping"},
		{StateStopped, "Stopped"},
		{StateCompleted, "Completed"},
		{StateFailed, "Failed"},
		{StateDisconnected, "Disconnected"},
		{State(99), "Unknown(99)"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			got := tt.state.String()
			if got != tt.expected {
				t.Errorf("State(%d).String() = %q, want %q", tt.state, got, tt.expected)
			}
		})
	}
}

// Fill the actual stream capacity so the next delivery has to wait.
func fullStream(t *testing.T, kind messages.MessageType) (*Pipeline, *messages.Message) {
	t.Helper()
	p := NewWithID(&mockTransport{}, uuid.New(), uuid.New())
	t.Cleanup(p.Cancel)
	capacity := cap(p.Output())
	if kind == messages.MessageTypeErrorRecord {
		capacity = cap(p.Error())
	}
	msg := &messages.Message{Type: kind, PipelineID: p.ID()}
	for range capacity {
		if err := p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	return p, msg
}

func TestPipeline_ChannelTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind messages.MessageType
	}{
		{"output", messages.MessageTypePipelineOutput},
		{"error", messages.MessageTypeErrorRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, msg := fullStream(t, tc.kind)
				const timeout = 100 * time.Millisecond
				p.SetChannelTimeout(timeout)
				start := time.Now()
				if err := p.HandleMessage(msg); !errors.Is(err, ErrBufferFull) {
					t.Fatalf("expected ErrBufferFull, got %v", err)
				}
				if elapsed := time.Since(start); elapsed != timeout {
					t.Errorf("delivery waited %v, want %v", elapsed, timeout)
				}
			})
		})
	}
}

func blockedDelivery(t *testing.T, p *Pipeline, msg *messages.Message) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- p.HandleMessage(msg) }()
	synctest.Wait()
	select {
	case err := <-result:
		t.Fatalf("delivery returned before the reader was ready: %v", err)
	default:
	}
	return result
}

func TestPipeline_ChannelBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, msg := fullStream(t, messages.MessageTypePipelineOutput)
		for range 5 {
			result := blockedDelivery(t, p, msg)
			<-p.Output()
			if err := <-result; err != nil {
				t.Fatalf("delivery after making room: %v", err)
			}
		}
	})
}

func TestPipeline_ChannelContextCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, msg := fullStream(t, messages.MessageTypePipelineOutput)
		result := blockedDelivery(t, p, msg)
		p.Cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

// TestPipeline_Builder tests the builder pattern methods.
func TestPipeline_Builder(t *testing.T) {
	transport := &mockTransport{}
	runspaceID := uuid.New()

	// given: a pipeline created with NewBuilder
	p := NewBuilder(transport, runspaceID)

	// then: pipeline should start in NotStarted state with valid ID
	if p.State() != StateNotStarted {
		t.Errorf("expected initial state NotStarted, got %v", p.State())
	}
	if p.ID() == uuid.Nil {
		t.Error("pipeline ID should not be nil")
	}

	// when: adding commands and parameters using fluent API
	result := p.AddCommand("Get-Process", false).
		AddParameter("Name", "powershell").
		AddCommand("Select-Object", false).
		AddParameter("Property", "Id").
		AddArgument("extraArg")

	// then: builder should return same pipeline for chaining
	if result != p {
		t.Error("builder methods should return the same pipeline for chaining")
	}
}

// TestPipeline_Error tests the Error() channel accessor.
func TestPipeline_Error(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a pipeline
	// when: accessing the Error channel
	errCh := p.Error()

	// then: should return a valid channel
	if errCh == nil {
		t.Fatal("Error() returned nil channel")
	}

	// Verify it's the same channel on multiple calls
	if p.Error() != errCh {
		t.Error("Error() should return the same channel on multiple calls")
	}
}

// TestPipeline_Fail tests the Fail() method for external failure signaling.
func TestPipeline_Fail(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a running pipeline
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Invoke(ctx); err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}
	if p.State() != StateRunning {
		t.Errorf("expected Running state, got %v", p.State())
	}

	// when: calling Fail() with an error
	testErr := errors.New("transport connection lost")
	p.Fail(testErr)

	// then: pipeline should transition to Failed state
	if p.State() != StateFailed {
		t.Errorf("expected Failed state after Fail(), got %v", p.State())
	}

	// then: Wait() should return the error
	err := p.Wait()
	if err == nil {
		t.Error("Wait() should return an error after Fail()")
	}
	if err.Error() != testErr.Error() {
		t.Errorf("Wait() error mismatch: got %v, want %v", err, testErr)
	}
}

// TestPipeline_Stop_InvalidState tests stopping a pipeline in an invalid state.
func TestPipeline_Stop_InvalidState(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a pipeline that has NOT been invoked (still NotStarted)
	// when: trying to stop it
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := p.Stop(ctx)

	// then: should return ErrInvalidState
	if err == nil {
		t.Error("expected error when stopping non-running pipeline")
	}
	if !errors.Is(err, ErrInvalidState) {
		t.Errorf("expected ErrInvalidState, got: %v", err)
	}
}

// TestPipeline_SendInput_InvalidState tests sending input to a non-running pipeline.
func TestPipeline_SendInput_InvalidState(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a pipeline that has NOT been invoked
	// when: trying to send input
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := p.SendInput(ctx, "test input")

	// then: should return ErrInvalidState
	if err == nil {
		t.Error("expected error when sending input to non-running pipeline")
	}
	if !errors.Is(err, ErrInvalidState) {
		t.Errorf("expected ErrInvalidState, got: %v", err)
	}
}

// TestPipeline_CloseInput_InvalidState tests closing input on a non-running pipeline.
func TestPipeline_CloseInput_InvalidState(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a pipeline that has NOT been invoked
	// when: trying to close input
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := p.CloseInput(ctx)

	// then: should return ErrInvalidState
	if err == nil {
		t.Error("expected error when closing input on non-running pipeline")
	}
	if !errors.Is(err, ErrInvalidState) {
		t.Errorf("expected ErrInvalidState, got: %v", err)
	}
}

// TestPipeline_Invoke_AlreadyRunning tests invoking an already-running pipeline.
func TestPipeline_Invoke_AlreadyRunning(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "Get-Process")

	// given: a pipeline that has been invoked
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Invoke(ctx); err != nil {
		t.Fatalf("first Invoke failed: %v", err)
	}

	// when: trying to invoke again
	err := p.Invoke(ctx)

	// then: should return ErrInvalidState
	if err == nil {
		t.Error("expected error when invoking already-running pipeline")
	}
	if !errors.Is(err, ErrInvalidState) {
		t.Errorf("expected ErrInvalidState, got: %v", err)
	}
}

func TestPipeline_NewWithID(t *testing.T) {
	transport := &mockTransport{}
	runspaceID := uuid.New()
	pipelineID := uuid.New()

	p := NewWithID(transport, runspaceID, pipelineID)

	if p.ID() != pipelineID {
		t.Errorf("expected pipeline ID %s, got %s", pipelineID, p.ID())
	}
	if p.State() != StateRunning {
		t.Errorf("expected StateRunning, got %v", p.State())
	}
}

func TestPipeline_HandleMessage_Streams(t *testing.T) {
	transport := &mockTransport{}
	p := New(transport, uuid.New(), "test")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.Invoke(ctx)

	checkStream := func(msgType messages.MessageType, data string, ch <-chan *messages.Message, name string) {
		msg := &messages.Message{
			Type:       msgType,
			PipelineID: p.ID(),
			Data:       []byte(data),
		}
		if err := p.HandleMessage(msg); err != nil {
			t.Errorf("%s HandleMessage failed: %v", name, err)
			return
		}
		select {
		case received := <-ch:
			if string(received.Data) != data {
				t.Errorf("%s mismatch: got %q, want %q", name, received.Data, data)
			}
		case <-time.After(100 * time.Millisecond):
			t.Errorf("%s timeout", name)
		}
	}

	checkStream(messages.MessageTypeErrorRecord, "error", p.Error(), "Error")
	checkStream(messages.MessageTypeWarningRecord, "warning", p.Warning(), "Warning")
	checkStream(messages.MessageTypeVerboseRecord, "verbose", p.Verbose(), "Verbose")
	checkStream(messages.MessageTypeDebugRecord, "debug", p.Debug(), "Debug")
	checkStream(messages.MessageTypeProgressRecord, "progress", p.Progress(), "Progress")
	checkStream(messages.MessageTypeInformationRecord, "info", p.Information(), "Information")
}

func TestPipeline_HandleMessage_HostCall(t *testing.T) {
	transport := &mockTransport{}
	p := NewWithID(transport, uuid.New(), uuid.New())
	defer p.Cancel()
	for _, call := range []*host.RemoteHostCall{
		{CallID: 123, MethodID: host.MethodIDWriteLine2, MethodParameters: []any{"test host call"}},
		{CallID: 124, MethodID: host.MethodIDReadLine},
	} {
		data, err := host.EncodeRemoteHostCall(call)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.HandleMessage(messages.NewPipelineHostCall(p.runspaceID, p.ID(), data)); err != nil {
			t.Fatal(err)
		}
	}
	sent := transport.GetSent()
	if len(sent) != 1 || sent[0].Type != messages.MessageTypePipelineHostResponse {
		t.Fatalf("expected only a ReadLine response, got %d messages", len(sent))
	}
	response, err := host.DecodeRemoteHostResponse(sent[0].Data)
	if err != nil || response.CallID != 124 || response.MethodID != host.MethodIDReadLine {
		t.Fatalf("ReadLine response = %v, %v", response, err)
	}
}

func TestPipeline_SendInputBatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []any
	}{
		{"empty", nil},
		{"single", []any{"hello"}},
		{"ordered", []any{"first", "second", "third", "fourth", "fifth"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &mockTransport{}
			p := New(tr, uuid.New(), "test-command")
			if err := p.Invoke(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := p.SendInputBatch(t.Context(), tc.items); err != nil {
				t.Fatal(err)
			}
			sent := tr.GetSent()
			if len(sent) != len(tc.items)+1 || sent[0].Type != messages.MessageTypeCreatePipeline {
				t.Fatalf("expected CREATE_PIPELINE followed by %d inputs, got %v", len(tc.items), sent)
			}
			checkBatchInputs(t, sent[1:], p.ID(), tc.items)
		})
	}
}

func checkBatchInputs(t *testing.T, sent []*messages.Message, id uuid.UUID, want []any) {
	t.Helper()
	d := serialization.NewDeserializer()
	defer d.Close()
	for i, msg := range sent {
		if msg.Type != messages.MessageTypePipelineInput || msg.PipelineID != id {
			t.Fatalf("input %d has type %v and pipeline %v, want PIPELINE_INPUT for %v", i, msg.Type, msg.PipelineID, id)
		}
		got, err := d.Deserialize(msg.Data)
		if err != nil || len(got) != 1 || got[0] != want[i] {
			t.Fatalf("input %d = %v, %v, want %q", i, got, err, want[i])
		}
	}
}

func TestPipeline_SendInputBatchErrors(t *testing.T) {
	for _, items := range [][]any{{1}, {1, 2}} {
		tr := &mockTransport{}
		p := New(tr, uuid.New(), "test-command")
		if err := p.SendInputBatch(t.Context(), items); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("before Invoke with %d items, got %v, want ErrInvalidState", len(items), err)
		}
		if err := p.Invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		cause := errors.New("network failure")
		tr.mu.Lock()
		tr.err = cause
		tr.mu.Unlock()
		if err := p.SendInputBatch(t.Context(), items); !errors.Is(err, cause) {
			t.Fatalf("sending %d items returned %v, want %v", len(items), err, cause)
		}
	}
}

func TestCancelTerminatesWithFullOutputAndKeepsFinalResult(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := NewWithContext(ctx, &mockTransport{}, uuid.New(), "test")
	if err := p.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.SetChannelTimeout(time.Hour)
	msg := &messages.Message{Type: messages.MessageTypePipelineOutput, PipelineID: p.ID()}
	for range cap(p.outputCh) {
		if err := p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	result := make(chan error, 1)
	go func() { result <- p.HandleMessage(msg) }()
	cancel()
	select {
	case <-p.Done():
	case <-time.After(time.Second):
		t.Fatal("cancellation did not complete with full output")
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("output delivery returned %v", err)
	}
	for range 2 {
		if err := p.Wait(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait returned %v", err)
		}
	}
	for range p.Output() {
		// Buffered records remain available after cancellation.
	}
	if err := p.HandleMessage(msg); !errors.Is(err, context.Canceled) {
		t.Fatalf("late delivery returned %v", err)
	}
}

func TestMalformedPipelineStateFailsPipeline(t *testing.T) {
	p := New(&mockTransport{}, uuid.New(), "test")
	if err := p.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	msg := &messages.Message{
		Type:       messages.MessageTypePipelineState,
		PipelineID: p.ID(),
		Data:       []byte(`<Obj RefId="0"><MS><I32 N="Other">4</I32></MS></Obj>`),
	}
	if err := p.HandleMessage(msg); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err == nil || p.State() != StateFailed {
		t.Fatalf("malformed pipeline state gave state=%v, error=%v", p.State(), err)
	}
}

func TestPipelineMessagesOwnSerializedBytes(t *testing.T) {
	tr := &mockTransport{}
	pl := New(tr, uuid.New(), "Write-Output 'stable-message'")
	msg, err := pl.CreateMessage()
	if err != nil {
		t.Fatal(err)
	}
	want := string(msg.Data)
	if err := pl.Invoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer pl.Cancel()
	if err := pl.SendInput(t.Context(), "input-data"); err != nil {
		t.Fatal(err)
	}
	input := tr.sent[len(tr.sent)-1]
	inputData := string(input.Data)
	// Reuse the serializer pool before inspecting either retained message.
	for range 32 {
		ser := serialization.NewSerializer()
		_, err := ser.SerializeRaw("different-content")
		ser.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if string(msg.Data) != want || string(input.Data) != inputData {
		t.Fatal("message retained a pooled serializer buffer")
	}
}

type versionTransport struct {
	mockTransport
	version string
}

func (tr *versionTransport) ServerProtocolVersion() string { return tr.version }

func TestInformationProtocolVersion(t *testing.T) {
	for _, tc := range []struct {
		version string
		allowed bool
	}{
		{"", true}, // A resumed transport may lack version information.
		{"2.2", false},
		{"2.02", false},
		{"2.2.0.0", false},
		{"2.3", true},
		{"2.03", true},
		{"2.10", true},
	} {
		tr := &versionTransport{version: tc.version}
		p := NewWithID(tr, uuid.New(), uuid.New())
		t.Cleanup(p.Cancel)
		msg := &messages.Message{Type: messages.MessageTypeInformationRecord, PipelineID: p.ID()}
		if err := p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
		if tc.allowed {
			if len(p.Information()) != 1 || p.State() != StateRunning {
				t.Fatalf("version %q dropped information", tc.version)
			}
		} else if len(p.Information()) != 0 || p.Wait() == nil || len(tr.signaled) != 1 {
			t.Fatalf("version %q accepted information or failed to signal", tc.version)
		}
	}
}

func TestPipelineHostResponseFailureStopsCommand(t *testing.T) {
	tr := &mockTransport{err: errors.New("reply failed")}
	p := NewWithID(tr, uuid.New(), uuid.New())
	defer p.Cancel()
	data, err := host.EncodeRemoteHostCall(&host.RemoteHostCall{CallID: 5, MethodID: host.MethodIDReadLine})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.HandleMessage(messages.NewPipelineHostCall(p.runspaceID, p.ID(), data)); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); !errors.Is(err, tr.err) || p.State() != StateFailed || len(tr.signaled) != 1 || tr.signaled[0] != p.ID() {
		t.Fatalf("state=%s signals=%v err=%v", p.State(), tr.signaled, err)
	}
}

func TestNeedsRemoteStop(t *testing.T) {
	// A local error can have exactly the same text as a remote failure.
	const failureText = "pipeline failed on server"
	local := NewWithID(&mockTransport{}, uuid.New(), uuid.New())
	if local.NeedsRemoteStop() {
		t.Fatal("running command requested cleanup")
	}
	local.Fail(errors.New(failureText))
	if !local.NeedsRemoteStop() {
		t.Fatal("local failure did not request a stop")
	}

	peer := NewWithID(&mockTransport{}, uuid.New(), uuid.New())
	failed := messages.NewPipelineState(peer.runspaceID, peer.ID(), messages.PipelineStateFailed, nil)
	if err := peer.HandleMessage(failed); err != nil {
		t.Fatal(err)
	}
	peer.Cancel()
	if err := peer.Wait(); err == nil || err.Error() != failureText || peer.NeedsRemoteStop() {
		t.Fatalf("server failure = %v, needs stop=%t", err, peer.NeedsRemoteStop())
	}

	tr := &mockTransport{signalErr: context.DeadlineExceeded}
	unconfirmed := NewWithID(tr, uuid.New(), uuid.New())
	if err := unconfirmed.Stop(t.Context()); !errors.Is(err, tr.signalErr) || !unconfirmed.NeedsRemoteStop() {
		t.Fatalf("signal failure = %v, needs stop=%t", err, unconfirmed.NeedsRemoteStop())
	}
}

type racingStopTransport struct {
	mockTransport
	ack chan struct{}
}

func (tr *racingStopTransport) SignalPipeline(_ context.Context, id uuid.UUID) error {
	// Model an acknowledgment already read from the wire when Cancel wins.
	<-tr.ack
	return tr.mockTransport.SignalPipeline(context.Background(), id)
}

func TestRemoteStopRacingCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &racingStopTransport{ack: make(chan struct{})}
		p := NewWithID(tr, uuid.New(), uuid.New())
		result := make(chan error, 1)
		go func() { result <- p.Stop(t.Context()) }()
		synctest.Wait()
		p.Cancel()
		if p.NeedsRemoteStop() {
			t.Error("cleanup raced a pending stop")
		}
		close(tr.ack)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if p.NeedsRemoteStop() || len(tr.signaled) != 1 || !errors.Is(p.Wait(), context.Canceled) {
			t.Fatal("acknowledgment lost or original cancellation overwritten")
		}
	})
}
