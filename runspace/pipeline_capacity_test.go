package runspace

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/pipeline"
)

func TestPipelineChannelCapacity(t *testing.T) {
	pool := NewWithContext(t.Context(), newMockTransport(), uuid.New())
	check := func(want int) {
		t.Helper()
		if got := pool.PipelineChannelCapacity(); got != want {
			t.Fatalf("capacity %d, want %d", got, want)
		}
	}
	check(100)
	for _, n := range []int{-1, pipeline.MaxChannelCapacity + 1} {
		if err := pool.SetPipelineChannelCapacity(n); err == nil {
			t.Fatalf("accepted %d", n)
		}
		check(100)
	}
	for _, n := range []int{pipeline.MaxChannelCapacity, 0, 3} {
		if err := pool.SetPipelineChannelCapacity(n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			check(100)
		} else {
			check(n)
		}
	}
	pool.ResumeOpened()
	if err := pool.SetPipelineChannelCapacity(4); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("late resize: %v", err)
	}
	pl, err := pool.CreatePipeline("1")
	if err != nil {
		t.Fatal(err)
	}
	defer pl.Cancel()
	builder, err := pool.CreatePipelineBuilder()
	if err != nil {
		t.Fatal(err)
	}
	defer builder.Cancel()
	recovered := pipeline.NewWithID(pool, pool.ID(), uuid.New())
	defer recovered.Cancel()
	for _, p := range []*pipeline.Pipeline{pl, builder, recovered} {
		for _, ch := range []<-chan *messages.Message{
			p.Output(), p.Error(), p.Warning(), p.Verbose(), p.Debug(), p.Progress(), p.Information(),
		} {
			if cap(ch) != 3 {
				t.Errorf("capacity %d, want 3", cap(ch))
			}
		}
	}
}

func TestSmallPipelineQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := NewWithContext(t.Context(), newMockTransport(), uuid.New())
		if err := pool.SetPipelineChannelCapacity(1); err != nil {
			t.Fatal(err)
		}
		pool.ResumeOpened()
		p, err := pool.CreatePipeline("1")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Cancel()
		if err = p.Invoke(t.Context()); err != nil {
			t.Fatal(err)
		}
		p.SetChannelTimeout(3 * time.Second)
		msg := &messages.Message{Type: messages.MessageTypePipelineOutput}
		if err = p.HandleMessage(msg); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err = p.HandleMessage(msg)
		if !errors.Is(err, pipeline.ErrBufferFull) || time.Since(start) != 3*time.Second {
			t.Fatalf("full queue returned %v after %s", err, time.Since(start))
		}
		done := make(chan error, 1)
		go func() { done <- p.HandleMessage(msg) }()
		synctest.Wait()
		start = time.Now()
		p.Cancel()
		if err := <-done; !errors.Is(err, p.Context().Err()) || !time.Now().Equal(start) {
			t.Fatalf("cancel returned %v after %s", err, time.Since(start))
		}
	})
}
