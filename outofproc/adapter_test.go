package outofproc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAdapterWrite(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	runspaceID := uuid.MustParse(pipelineGUIDText)
	adapter := NewAdapter(transport, runspaceID)
	t.Cleanup(func() { _ = adapter.Close() })

	testData := []byte("Hello, PSRP!")
	n, err := adapter.Write(testData)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if n != len(testData) {
		t.Errorf("Write() n = %d, want %d", n, len(testData))
	}

	output := buf.String()
	if !strings.Contains(output, "Stream='Default'") {
		t.Error("missing Stream attribute in output")
	}
	// Write should use NULL GUID for session-level data, not the runspace ID
	if !strings.Contains(output, "PSGuid='00000000-0000-0000-0000-000000000000'") {
		t.Errorf("expected NULL GUID for session-level write, got: %s", output)
	}
	// "Hello, PSRP!" base64 encoded is "SGVsbG8sIFBTUlAh"
	if !strings.Contains(output, "SGVsbG8sIFBTUlAh") {
		t.Errorf("missing base64 data in output, got: %s", output)
	}
}

func TestAdapterRead(t *testing.T) {
	// Simulate server sending data
	// "TestData" base64 encoded is "VGVzdERhdGE="
	input := "<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>VGVzdERhdGE=</Data>\n"

	transport := NewTransport(strings.NewReader(input), io.Discard)
	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(adapter.cancel) // Cancel context to stop read loop

	// Give the read loop time to process the packet
	time.Sleep(50 * time.Millisecond)

	buf := make([]byte, 100)
	n, err := adapter.Read(buf)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}

	got := string(buf[:n])
	if got != "TestData" {
		t.Errorf("Read() = %q, want %q", got, "TestData")
	}
}

func TestAdapterMultipleReads(t *testing.T) {
	// Simulate multiple data packets
	input := `<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>Zmlyc3Q=</Data>
<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>c2Vjb25k</Data>
<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>dGhpcmQ=</Data>
`

	transport := NewTransport(strings.NewReader(input), io.Discard)
	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(adapter.cancel)

	// Give the read loop time to process all packets
	time.Sleep(100 * time.Millisecond)

	expected := []string{"first", "second", "third"}
	for i, want := range expected {
		buf := make([]byte, 100)
		n, err := adapter.Read(buf)
		if err != nil {
			t.Fatalf("Read() #%d error = %v", i+1, err)
		}
		got := string(buf[:n])
		if got != want {
			t.Errorf("Read() #%d = %q, want %q", i+1, got, want)
		}
	}
}

func TestAdapterReadAfterEOF(t *testing.T) {
	// Test that we can read all pending data even after transport EOF
	input := "<Data Stream='Default' PSGuid='00000000-0000-0000-0000-000000000000'>dGVzdA==</Data>\n"

	transport := NewTransport(strings.NewReader(input), io.Discard)
	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(adapter.cancel)

	// Wait for read loop to process and hit EOF
	time.Sleep(100 * time.Millisecond)

	// Should still be able to read the buffered data
	buf := make([]byte, 100)
	n, err := adapter.Read(buf)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if string(buf[:n]) != testPayload {
		t.Errorf("Read() = %q, want %q", string(buf[:n]), testPayload)
	}

	// Next read should return EOF
	_, err = adapter.Read(buf)
	if err != io.EOF {
		t.Errorf("second Read() error = %v, want EOF", err)
	}
}

func TestAdapterSendCommand(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(func() { _ = adapter.Close() })

	pipelineID := uuid.MustParse(secondGUIDText)
	err := adapter.SendCommand(pipelineID)
	if err != nil {
		t.Fatalf("SendCommand() error = %v", err)
	}

	output := buf.String()
	expected := commandPacketText
	if output != expected {
		t.Errorf("SendCommand() output = %q, want %q", output, expected)
	}
}

func TestAdapterSendPipelineData(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(func() { _ = adapter.Close() })

	pipelineID := uuid.MustParse(secondGUIDText)
	err := adapter.SendPipelineData(pipelineID, []byte(testPayload))
	if err != nil {
		t.Fatalf("SendPipelineData() error = %v", err)
	}

	output := buf.String()
	// Should use the pipeline GUID, not NULL GUID
	if !strings.Contains(output, "PSGuid='abcdef12-3456-7890-abcd-ef1234567890'") {
		t.Errorf("SendPipelineData() should use pipeline GUID, got: %s", output)
	}
}

func TestAdapterSendSignal(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)

	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(func() { _ = adapter.Close() })

	pipelineID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	err := adapter.SendSignal(pipelineID)
	if err != nil {
		t.Fatalf("SendSignal() error = %v", err)
	}

	output := buf.String()
	expected := signalPacketText
	if output != expected {
		t.Errorf("SendSignal() output = %q, want %q", output, expected)
	}
}

func TestAdapterAckObservers(t *testing.T) {
	a, peer := pipeAdapter(t)
	id := uuid.New()
	for _, tc := range []struct {
		name string
		typ  PacketType
		set  func(func(uuid.UUID))
	}{
		{"command", PacketTypeCommandAck, a.SetCommandAckHandler},
		{"close", PacketTypeCloseAck, a.SetCloseAckHandler},
		{"signal", PacketTypeSignalAck, a.SetSignalAckHandler},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := make(chan uuid.UUID, 1)
			tc.set(func(id uuid.UUID) { observed <- id })
			if err := peer.sendControl(t.Context(), tc.typ, id); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-observed:
				if got != id {
					t.Fatalf("ack GUID = %s, want %s", got, id)
				}
			case <-time.After(time.Second):
				t.Fatal("ack observer was not called")
			}
		})
	}
}

func TestAdapterTransport(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	adapter := NewAdapter(transport, NullGUID)
	t.Cleanup(adapter.cancel)

	if adapter.Transport() != transport {
		t.Error("Transport() did not return the expected transport")
	}
}

func TestAdapterClose(t *testing.T) {
	var buf bytes.Buffer
	transport := NewTransport(strings.NewReader(""), &buf)
	adapter := NewAdapter(transport, NullGUID)

	err := adapter.Close()
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// The remote CloseRunspace exchange is separate from local teardown.
	output := buf.String()
	if output != "" {
		t.Errorf("Close() should not send any packets, got: %s", output)
	}
}

func pipeAdapter(t *testing.T) (*Adapter, *Transport) {
	t.Helper()
	client, server := net.Pipe()
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	a := NewAdapter(NewTransportWithOwnedReader(client, client), NullGUID)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a, NewTransportFromReadWriter(server)
}

func TestClientDoesNotAcknowledgeServerData(t *testing.T) {
	var wire, replies bytes.Buffer
	if err := NewTransport(nil, &wire).SendData(NullGUID, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	a := NewAdapter(NewTransport(&wire, &replies), NullGUID)
	data, err := io.ReadAll(a)
	if err != nil || string(data) != "hello" {
		t.Fatalf("read data: %q, %v", data, err)
	}
	if replies.Len() != 0 {
		t.Fatal("client acknowledged server output")
	}
}

func TestPipelineCloseMatchesGuidAndSharesInFlightRequest(t *testing.T) {
	a, peer := pipeAdapter(t)
	first, second := uuid.New(), uuid.New()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	createPipeCommand(ctx, t, a, peer, first)
	createPipeCommand(ctx, t, a, peer, second)
	firstResult, secondResult := make(chan error, 1), make(chan error, 1)
	go func() { firstResult <- a.ClosePipelineContext(ctx, first) }()
	go func() { secondResult <- a.ClosePipelineContext(ctx, second) }()
	seen := make(map[uuid.UUID]bool)
	for range 2 {
		seen[receiveTestPacket(t, peer, PacketTypeClose).PSGuid] = true
	}
	if !seen[first] || !seen[second] {
		t.Fatal("expected a separate close for each pipeline")
	}
	// A duplicate registration attaches to the first request without sending
	// another Close packet for the same pipeline.
	duplicate, send, err := a.registerControl(ctx, controlKey{PacketTypeCloseAck, first}, false)
	if err != nil || send || duplicate == nil {
		t.Fatalf("duplicate registration: request %v, send %v, error %v", duplicate, send, err)
	}
	if err := peer.SendCloseAck(second); err != nil {
		t.Fatal(err)
	}
	if err := <-secondResult; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-firstResult:
		t.Fatalf("first close completed on a different GUID: %v", err)
	default:
	}
	if err := peer.SendCloseAck(first); err != nil {
		t.Fatal(err)
	}
	if err := <-firstResult; err != nil {
		t.Fatal(err)
	}
	if err := waitControl(ctx, duplicate); err != nil {
		t.Fatal(err)
	}
	if err := a.ClosePipelineContext(ctx, first); err != nil {
		t.Fatalf("repeat a confirmed close: %v", err)
	}
}

func TestPipelineCloseCancellationAndLateAcknowledgement(t *testing.T) {
	a, peer := pipeAdapter(t)
	id := uuid.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	createPipeCommand(ctx, t, a, peer, id)
	result := make(chan error, 1)
	go func() { result <- a.ClosePipelineContext(ctx, id) }()
	packet, err := peer.ReceivePacket()
	if err != nil || packet.Type != PacketTypeClose || packet.PSGuid != id {
		t.Fatalf("receive close request: %v, %v", packet, err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("wait for canceled close: %v", err)
	}

	done := make(chan struct{})
	a.SetCloseAckHandler(func(uuid.UUID) { close(done) })
	if err := peer.SendCloseAck(id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("late acknowledgment was not consumed")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.inflight) != 0 {
		t.Fatal("late acknowledgment failed to retire the wire request")
	}
}

func receiveTestPacket(t *testing.T, peer *Transport, typ PacketType) *Packet {
	t.Helper()
	packet, err := peer.ReceivePacket()
	if err != nil || packet.Type != typ {
		t.Fatalf("receive %s packet: %v, %v", typ, packet, err)
	}
	return packet
}

func createPipeCommand(ctx context.Context, t *testing.T, a *Adapter, peer *Transport, id uuid.UUID) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- a.SendCommandContext(ctx, id) }()
	packet, err := peer.ReceivePacket()
	if err != nil || packet.Type != PacketTypeCommand || packet.PSGuid != id {
		t.Fatalf("receive command request: %v, %v", packet, err)
	}
	if err := peer.sendControl(ctx, PacketTypeCommandAck, id); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestAdapterInterruptsOwnedReaderOnCancel(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	a := NewAdapterWithContext(ctx, NewTransportWithOwnedReader(client, client), NullGUID)
	cancel()
	select {
	case <-a.readLoopDone:
	case <-time.After(time.Second):
		t.Fatal("adapter did not interrupt owned reader")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

type blockingReader struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingReader) Read([]byte) (int, error) {
	close(r.started)
	<-r.release
	return 0, io.EOF
}

func TestAdapterReportsBlockedBorrowedReader(t *testing.T) {
	reader := &blockingReader{make(chan struct{}), make(chan struct{})}
	a := NewAdapter(NewTransport(reader, io.Discard), NullGUID)
	t.Cleanup(func() {
		close(reader.release)
		<-a.readLoopDone
	})
	<-reader.started
	if err := a.Close(); !errors.Is(err, ErrReaderStillBlocked) {
		t.Fatalf("close blocked reader: %v", err)
	}
}

func TestReceiveQueueBackpressureAndControl(t *testing.T) {
	a, peer := pipeAdapter(t)
	frame := make([]byte, 512*1024)
	const bufferedFrames = 7
	for range bufferedFrames {
		if err := peer.SendData(NullGUID, frame); err != nil {
			t.Fatal(err)
		}
	}
	// A large buffered output stream must still allow control traffic through.
	id := uuid.New()
	result := make(chan error, 1)
	go func() { result <- a.SignalPipeline(t.Context(), id) }()
	packet, err := peer.ReceivePacket()
	if err != nil || packet.Type != PacketTypeSignal || packet.PSGuid != id {
		t.Fatalf("receive signal: %v, %v", packet, err)
	}
	if err := peer.SendSignalAck(id); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}

	// One additional decoded packet waits for a consumer. Further writes
	// back up on the wire until the consumer makes room.
	if err := peer.SendData(NullGUID, frame); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- peer.SendData(NullGUID, frame) }()
	select {
	case err := <-written:
		t.Fatalf("expected backpressure from full queue, write returned %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	a.mu.Lock()
	queued := a.pendingBytes
	a.mu.Unlock()
	if queued > maxPendingBytes {
		t.Fatalf("queued %d bytes, limit %d", queued, maxPendingBytes)
	}
	if _, err := io.CopyN(io.Discard, a, int64((bufferedFrames+2)*len(frame))); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
}

func TestReadContextLeavesAdapterUsable(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	a := NewAdapter(NewTransportWithOwnedReader(client, client), uuid.New())
	defer func() { _ = a.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.ReadContext(ctx, make([]byte, 1)); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read deadline: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("adapter ignored caller deadline")
	}
	if err := server.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := NewTransportFromReadWriter(server)
	if err := peer.SendData(NullGUID, []byte{42}); err != nil {
		t.Fatal(err)
	}
	var buf [1]byte
	if n, err := a.ReadContext(ctx, buf[:]); n != 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Error("canceled read consumed data")
	}
	if n, err := a.Read(buf[:]); err != nil || n != 1 || buf[0] != 42 {
		t.Fatalf("next read: %d %v", n, err)
	}
}
