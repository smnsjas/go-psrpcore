package runspace

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

type pendingCreation struct {
	bytes.Buffer
	started chan struct{}
}

func (p *pendingCreation) SendCommandContext(ctx context.Context, _ uuid.UUID) error {
	close(p.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestCreatePipelineContextCancelsWaitingCommand(t *testing.T) {
	wire := &pendingCreation{started: make(chan struct{})}
	pool := New(wire, uuid.New())
	pool.ResumeOpened()
	defer func() {
		if err := pool.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := pool.CreatePipelineContext(ctx, "Get-Date"); result <- err }()
	select {
	case <-wire.started:
	case <-time.After(time.Second):
		t.Fatal("command never sent")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("command returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("command ignored cancellation")
	}
	if len(pool.GetActivePipelineIDs()) != 0 {
		t.Fatal("aborted command remained registered")
	}
}
