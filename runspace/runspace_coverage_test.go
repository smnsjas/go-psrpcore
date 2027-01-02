package runspace

import (
	"bytes"
	"context"
	"log"
	"testing"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

// TestSetLogger verifies the SetLogger method
func TestSetLogger(t *testing.T) {
	// given
	transport := newMockTransport()
	pool := New(transport, uuid.New())
	var buf bytes.Buffer
	logger := log.New(&buf, "TEST: ", 0)

	// when
	if err := pool.SetLogger(logger); err != nil {
		t.Fatal(err)
	}
	// pool.EnableDebugLogging() // Don't call this, it overwrites our logger!
	pool.logf("test log message")

	// then
	if buf.String() == "" {
		t.Error("Logger did not capture output")
	}
	if !bytes.Contains(buf.Bytes(), []byte("test log message")) {
		t.Errorf("Expected 'test log message' in log, got: %s", buf.String())
	}
}

// TestSetMessageID verifies SetMessageID
func TestSetMessageID(t *testing.T) {
	// given
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	// when
	pool.SetMessageID(100)

	if got := pool.CurrentMessageID(); got != 100 {
		t.Errorf("current message ID = %d, want 100", got)
	}
}

func TestGetActivePipelineIDs(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	ids := pool.GetActivePipelineIDs()
	if len(ids) != 0 {
		t.Errorf("Expected 0 active pipelines, got %d", len(ids))
	}
}

// TestRunspacePool_Host covers the Host accessor
func TestRunspacePool_Host(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	if pool.Host() == nil {
		t.Error("Host() returned nil")
	}
}

// TestDisconnect covers basic state check of Disconnect
func TestDisconnect(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	// Should fail if not opened
	err := pool.Disconnect()
	if err == nil {
		t.Error("Expected error when disconnecting unopened pool")
	}
	pool.ResumeOpened()
	defer pool.cancel()
	pl := adoptHostPipeline(t, pool)
	if err = pool.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if pl.State() != pipeline.StateDisconnected || pl.NeedsRemoteStop() || transport.writeBuf.Len() != 0 {
		t.Fatalf("detached pipeline state=%s, needs stop=%t", pl.State(), pl.NeedsRemoteStop())
	}
}

// TestSendMessage covers SendMessage
func TestSendMessage(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	msg := &messages.Message{
		Destination: messages.DestinationServer,
		Type:        messages.MessageTypeGetCommandMetadata,
		Data:        []byte{},
	}

	// SendMessage doesn't enforce StateOpened because it handles handshake messages too.
	// So we expect it to SUCCEED and write to the transport.
	err := pool.SendMessage(context.Background(), msg)
	if err != nil {
		t.Errorf("SendMessage failed: %v", err)
	}

	// Verify transport received data
	if transport.writeBuf.Len() == 0 {
		t.Error("Expected transport to receive data")
	}
}

// TestGetHandshakeFragments covers the handshake fragment generation
func TestGetHandshakeFragments(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	frags, err := pool.GetHandshakeFragments()
	if err != nil {
		t.Fatalf("GetHandshakeFragments failed: %v", err)
	}

	if len(frags) == 0 {
		t.Error("Expected context fragments, got 0")
	}
}

// TestGetConnectHandshakeFragments covers the connect handshake fragment generation
func TestGetConnectHandshakeFragments(t *testing.T) {
	transport := newMockTransport()
	pool := New(transport, uuid.New())

	frags, err := pool.GetConnectHandshakeFragments()
	if err != nil {
		t.Fatalf("GetConnectHandshakeFragments failed: %v", err)
	}

	if len(frags) == 0 {
		t.Error("Expected connect fragments, got 0")
	}
}
