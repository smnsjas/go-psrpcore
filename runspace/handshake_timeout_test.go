package runspace

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/fragments"
	"github.com/smnsjas/go-psrpcore/outofproc"
)

func TestPoolOpenReadDeadline(t *testing.T) {
	const body = "data"
	for _, stage := range []string{"header", body} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, server := net.Pipe()
				id := uuid.New()
				adapter := outofproc.NewAdapter(outofproc.NewTransportFromReadWriter(client), id)
				defer func() {
					_ = server.Close()
					_ = client.Close()
					_ = adapter.Close()
				}()
				pool := NewWithContext(t.Context(), adapter, id)
				const limit = 3 * time.Second
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- pool.Open(ctx) }()

				peer := outofproc.NewTransportFromReadWriter(server)
				request, err := peer.ReceivePacket()
				if err != nil || request.Type != outofproc.PacketTypeData {
					t.Fatalf("receive capability request = %v, %v", request, err)
				}
				if err := peer.SendDataAck(request.PSGuid); err != nil {
					t.Fatal(err)
				}
				if stage == body {
					// Announce two bytes and provide only the first one.
					partial := make([]byte, fragments.HeaderSize+1)
					binary.BigEndian.PutUint32(partial[17:21], 2)
					if err := peer.SendData(uuid.Nil, partial); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case err := <-result:
					if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "read fragment "+stage) {
						t.Fatalf("Open with stalled %s = %v", stage, err)
					}
					if elapsed := time.Since(start); elapsed != limit || pool.State() != StateBroken {
						t.Fatalf("Open returned after %v in state %v", elapsed, pool.State())
					}
				case <-time.After(45 * time.Second):
					t.Fatal("Open kept waiting for the peer after the caller deadline")
				}
			})
		})
	}
}

type quietConnectTransport struct{}

func (quietConnectTransport) Read([]byte) (int, error) {
	return 0, errors.New("expected a context-aware read")
}

func (quietConnectTransport) ReadContext(ctx context.Context, _ []byte) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func (quietConnectTransport) Write(data []byte) (int, error) { return len(data), nil }

func TestConnectDeadline(t *testing.T) {
	for _, tc := range []struct {
		name           string
		deadline, want time.Duration
	}{
		{"longer deadline", 150 * time.Second, 150 * time.Second},
		{"shorter deadline", 3 * time.Second, 3 * time.Second},
		{"fallback", 0, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.deadline)
					defer cancel()
				}
				pool := NewWithContext(t.Context(), quietConnectTransport{}, uuid.New())
				start := time.Now()
				err := pool.Connect(ctx)
				if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != tc.want {
					t.Fatalf("Connect = %v after %v, want deadline exceeded after %v", err, elapsed, tc.want)
				}
				if pool.State() != StateBroken {
					t.Fatalf("timed-out Connect left state %v", pool.State())
				}
			})
		})
	}
}
