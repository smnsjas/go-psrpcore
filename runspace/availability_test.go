package runspace

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

func TestWaitForAvailability_BlocksWhenZero(t *testing.T) {
	transport := &mockTransport{}
	pool := New(transport, uuid.New())

	// Set pool to Opened state (prerequisite for WaitForAvailability)
	pool.mu.Lock()
	pool.state = StateOpened
	pool.mu.Unlock()

	// Availability is 0 by default
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := pool.WaitForAvailability(ctx, 1)
	elapsed := time.Since(start)

	// Should timeout
	if err != context.DeadlineExceeded {
		t.Errorf("Expected context.DeadlineExceeded, got %v", err)
	}

	// Should have waited close to timeout duration
	if elapsed < 90*time.Millisecond {
		t.Errorf("Wait returned too quickly: %v", elapsed)
	}
}

func TestWaitForAvailability_ReturnsWhenAvailable(t *testing.T) {
	transport := &mockTransport{}
	pool := New(transport, uuid.New())

	// Set pool to Opened state
	pool.mu.Lock()
	pool.state = StateOpened
	pool.mu.Unlock()

	// Set availability to non-zero
	pool.availabilityMu.Lock()
	pool.availableRunspaces = 3
	pool.availabilityMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	start := time.Now()
	err := pool.WaitForAvailability(ctx, 1)
	elapsed := time.Since(start)

	// Should succeed immediately
	if err != nil {
		t.Errorf("Expected no error, got %v", err)
	}

	// Should return quickly (fast path)
	if elapsed > 50*time.Millisecond {
		t.Errorf("Wait took too long: %v", elapsed)
	}
}

func TestWaitForAvailability_FailsWhenNotOpened(t *testing.T) {
	transport := &mockTransport{}
	pool := New(transport, uuid.New())

	// Pool is in StateBeforeOpen by default

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	err := pool.WaitForAvailability(ctx, 1)

	// Should fail with state error
	if err == nil {
		t.Error("Expected error when pool not opened, got nil")
	}

	// Error message should mention state
	if err != nil && err.Error() == "" {
		t.Error("Expected non-empty error message")
	}
}

func TestWaitForAvailability_ChannelNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := New(newMockTransport(), uuid.New())
		pool.ResumeOpened()

		const waiters = 4
		results := make(chan error, waiters)
		for range waiters {
			go func() { results <- pool.WaitForAvailability(t.Context(), 2) }()
		}
		synctest.Wait()
		pool.updateAvailability(1)
		synctest.Wait()
		select {
		case err := <-results:
			t.Fatalf("a waiter finished below the requested availability: %v", err)
		default:
		}

		pool.updateAvailability(2)
		synctest.Wait()
		for range waiters {
			select {
			case err := <-results:
				if err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("an availability waiter missed the broadcast")
			}
		}
	})
}

func TestWaitForAvailability_EndsWhenPoolCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := New(newMockTransport(), uuid.New())
		pool.ResumeOpened()
		result := make(chan error, 1)
		go func() { result <- pool.WaitForAvailability(t.Context(), 1) }()
		synctest.Wait()
		if err := pool.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, ErrNotOpen) && !errors.Is(err, context.Canceled) {
				t.Fatalf("wait error after closure = %v", err)
			}
		default:
			t.Fatal("availability waiter remained blocked after closure")
		}
	})
}

func TestRunspaceUtilization(t *testing.T) {
	transport := &mockTransport{}
	pool := New(transport, uuid.New())

	// Set max runspaces
	pool.mu.Lock()
	pool.maxRunspaces = 5
	pool.negotiatedMaxRunspaces = 5
	pool.mu.Unlock()

	// Set availability
	pool.availabilityMu.Lock()
	pool.availableRunspaces = 3
	pool.availabilityMu.Unlock()

	available, total := pool.RunspaceUtilization()

	if available != 3 {
		t.Errorf("Expected available=3, got %d", available)
	}
	if total != 5 {
		t.Errorf("Expected total=5, got %d", total)
	}
}

func TestRunspaceUtilization_BeforeNegotiation(t *testing.T) {
	transport := &mockTransport{}
	pool := New(transport, uuid.New())

	// Set only maxRunspaces (not negotiated yet)
	pool.mu.Lock()
	pool.maxRunspaces = 3
	pool.negotiatedMaxRunspaces = 0 // Not negotiated
	pool.mu.Unlock()

	available, total := pool.RunspaceUtilization()

	// Should fall back to configured max
	if total != 3 {
		t.Errorf("Expected total=3 (fallback to maxRunspaces), got %d", total)
	}
	if available != 0 {
		t.Errorf("Expected available=0, got %d", available)
	}
}
