package outofproc

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

func TestQueueWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _ := quietAdapter(t)
		results := make(chan byte, 2)
		for range 2 {
			go func() {
				var data [1]byte
				if _, err := a.Read(data[:]); err != nil {
					t.Error(err)
				}
				results <- data[0]
			}()
		}
		synctest.Wait()
		for _, v := range []byte{1, 2} {
			if err := a.enqueue([]byte{v}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := <-results; got != v {
				t.Fatalf("read %d, want %d", got, v)
			}
		}
	})
}

func quietAdapter(t *testing.T) (*Adapter, *Transport) {
	t.Helper()
	r, w := io.Pipe()
	a := NewAdapter(NewTransportWithOwnedReader(r, io.Discard), NullGUID)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return a, NewTransport(nil, w)
}

func TestAdapterReadQuietGuest(t *testing.T) {
	for _, limit := range []time.Duration{0, 150 * time.Second} {
		t.Run(limit.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, peer := quietAdapter(t)
				read := a.Read
				if limit != 0 {
					ctx, cancel := context.WithTimeout(t.Context(), limit)
					defer cancel()
					read = func(p []byte) (int, error) { return a.ReadContext(ctx, p) }
				}
				result := make(chan error, 1)
				buf := make([]byte, 2)
				go func() {
					_, err := read(buf)
					result <- err
				}()
				synctest.Wait()
				time.Sleep(90 * time.Second)
				if err := peer.SendData(NullGUID, []byte("ok")); err != nil {
					t.Fatal(err)
				}
				if err := <-result; err != nil || string(buf) != "ok" {
					t.Fatalf("read after 90s of silence = %q, %v", buf, err)
				}
			})
		})
	}
}

func TestAdapterAckTimeout(t *testing.T) {
	const extended = 20 * time.Second
	for _, tc := range []struct {
		name                   string
		budget, deadline, want time.Duration
	}{
		{"default", 0, 150 * time.Second, 5 * time.Second},
		{"extended", extended, 150 * time.Second, extended},
		{"shorter caller deadline", extended, time.Second, time.Second},
		{"no caller deadline", extended, 0, extended},
		{"reset", -1, 0, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, _ := quietAdapter(t)
				if tc.budget != 0 {
					a.SetAckTimeout(tc.budget)
				}
				id := uuid.New()
				operations := []func(context.Context) error{
					func(ctx context.Context) error {
						_, err := a.WriteContext(ctx, []byte("data"))
						return err
					},
					func(ctx context.Context) error { return a.SendPipelineDataContext(ctx, id, []byte("data")) },
					func(ctx context.Context) error { return a.SignalPipeline(ctx, id) },
					func(ctx context.Context) error { return a.CloseRunspace(ctx, NullGUID) },
				}
				for i, op := range operations {
					ctx := t.Context()
					cancel := func() {}
					if tc.deadline != 0 {
						ctx, cancel = context.WithTimeout(ctx, tc.deadline)
					}
					start := time.Now()
					err := op(ctx)
					cancel()
					if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != tc.want {
						t.Fatalf("operation %d = %v after %v, want deadline exceeded after %v", i, err, elapsed, tc.want)
					}
				}
			})
		})
	}
}

func TestAdapterExtendedAckBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, peer := quietAdapter(t)
		const budget = 10 * time.Second
		a.SetAckTimeout(budget)
		result := make(chan error, 1)
		go func() {
			_, err := a.WriteContext(t.Context(), []byte("request"))
			result <- err
		}()
		synctest.Wait()
		time.Sleep(8 * time.Second)
		if err := peer.SendDataAck(NullGUID); err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil {
			t.Fatalf("delayed DataAck within budget: %v", err)
		}

		// The command and session must share the same close deadline.
		id := uuid.New()
		if err := a.SendCommand(id); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		go func() { result <- a.CloseRunspace(t.Context(), NullGUID) }()
		synctest.Wait()
		time.Sleep(8 * time.Second)
		if err := peer.SendCloseAck(id); err != nil {
			t.Fatal(err)
		}
		err := <-result
		if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != budget {
			t.Fatalf("CloseRunspace = %v after %v, want deadline exceeded after %v", err, elapsed, budget)
		}
	})
}
