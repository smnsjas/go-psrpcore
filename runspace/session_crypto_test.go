package runspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"testing"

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
