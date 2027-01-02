package runspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/serialization"
)

func TestSessionProviderLifetime(t *testing.T) {
	provider := &sessionProvider{}
	rand.Read(provider.key[:])
	pool := New(&bytes.Buffer{}, uuid.New())
	pool.sessionCrypto.provider = provider
	retained := pool.EncryptionProvider()
	for _, input := range []string{"", "12345678", "a\x00b", "Ü 🧪"} {
		wire, err := retained.Encrypt([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := retained.Decrypt(wire)
		if err != nil || string(plain) != input {
			t.Fatal("secure value round trip failed")
		}
		clear(plain)
	}
	if _, err := retained.Decrypt([]byte{1}); err == nil {
		t.Error("accepted incomplete ciphertext")
	}
	pool.cleanup(StateClosed, nil)
	if pool.EncryptionProvider() != nil {
		t.Error("closed pool still provides a key")
	}
	if _, err := retained.Encrypt(nil); !errors.Is(err, serialization.ErrNoSessionKey) {
		t.Error("retained provider still works")
	}
	if provider.key != [32]byte{} {
		t.Error("session key was retained after close")
	}
}

func TestSessionExchangeRequiresActivePool(t *testing.T) {
	pool := New(&bytes.Buffer{}, uuid.New())
	defer pool.cleanup(StateClosed, nil)
	if err := pool.ExchangeSessionKey(t.Context()); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("inactive pool: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pool.ExchangeSessionKey(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled exchange: %v", err)
	}
	if err := pool.handleSessionKey(t.Context(), &messages.Message{Type: messages.MessageTypeEncryptedSessionKey}); err == nil {
		t.Error("unsolicited session key accepted")
	}
}

func TestSessionShutdownWakesWaiters(t *testing.T) {
	state := sessionCrypto{ready: make(chan struct{})}
	state.close()
	state.close()
	select {
	case <-state.ready:
		if !errors.Is(state.err, ErrNotOpen) {
			t.Error("shutdown missing exchange failure")
		}
	default:
		t.Error("pending key exchange did not complete")
	}
}

type silentKeyTransport struct {
	*remoteCloseTransport
	blockAck bool
}

func (silentKeyTransport) ReadContext(ctx context.Context, _ []byte) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func (tr silentKeyTransport) WriteContext(ctx context.Context, data []byte) (int, error) {
	n, err := tr.Write(data)
	if tr.blockAck && err == nil {
		<-ctx.Done()
		return n, ctx.Err()
	}
	return n, err
}

func TestSessionKeyTransferTimeout(t *testing.T) {
	t.Run("missing key", func(t *testing.T) { testSessionKeyTransferTimeout(t, false) })
	t.Run("missing write acknowledgment", func(t *testing.T) { testSessionKeyTransferTimeout(t, true) })
}

func testSessionKeyTransferTimeout(t *testing.T, blockAck bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		tr := silentKeyTransport{
			remoteCloseTransport: &remoteCloseTransport{newMockTransport(), make(chan uuid.UUID, 1), make(chan error, 1)},
			blockAck:             blockAck,
		}
		tr.result <- nil
		pool := New(tr, uuid.New())
		defer pool.cancel()
		pool.ResumeOpened()
		pool.StartDispatchLoop()
		result := make(chan error, 2)
		for range 2 {
			go func() { result <- pool.ExchangeSessionKey(t.Context()) }()
		}
		synctest.Wait()
		msg, err := tr.readMessage()
		if err != nil || msg.Type != messages.MessageTypePublicKey || tr.writeBuf.Len() != 0 {
			t.Fatalf("expected a single PUBLIC_KEY, got %v, %v", msg, err)
		}
		time.Sleep(time.Minute - time.Millisecond)
		if pool.State() != StateOpened || len(result) != 0 {
			t.Fatal("session key transfer expired too early")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if pool.State() != StateClosed || len(tr.started) != 1 || <-tr.started != pool.ID() {
			t.Fatal("timeout did not close the associated pool")
		}
		if len(result) != 2 || !errors.Is(<-result, context.DeadlineExceeded) || !errors.Is(<-result, context.DeadlineExceeded) {
			t.Fatal("timeout did not reach both callers")
		}
	})
}

func TestSessionKeyTransferCompletesBeforeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := silentKeyTransport{remoteCloseTransport: &remoteCloseTransport{mockTransport: newMockTransport()}, blockAck: true}
		pool := New(tr, uuid.New())
		defer pool.cancel()
		pool.ResumeOpened()
		pool.StartDispatchLoop()
		request := &messages.Message{Type: messages.MessageTypePublicKeyRequest}
		if err := pool.handleSessionKey(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		pool.sessionCrypto.finish(&sessionProvider{}, nil)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if pool.State() != StateOpened || pool.EncryptionProvider() == nil {
			t.Fatal("completed exchange expired")
		}
	})
}
