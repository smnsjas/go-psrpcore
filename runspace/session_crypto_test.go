package runspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"math/big"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/objects"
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
		request := &messages.Message{Type: messages.MessageTypePublicKeyRequest, Data: []byte("<S/>")}
		if err := pool.handleSessionKey(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		msg, err := tr.readMessage()
		if err != nil {
			t.Fatal(err)
		}
		var peer sessionProvider
		rand.Read(peer.key[:])
		defer peer.close()
		reply := sessionKeyReply(t, msg, peer.key[:])
		if err := pool.handleSessionKey(t.Context(), reply); err != nil {
			t.Fatal(err)
		}
		checkCredential(t, pool.EncryptionProvider(), &peer)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if pool.State() != StateOpened || pool.EncryptionProvider() == nil {
			t.Fatal("completed exchange expired")
		}
	})
}

func TestInvalidKeyRequest(t *testing.T) {
	pool := New(newMockTransport(), uuid.New())
	defer pool.cleanup(StateClosed, nil)
	for _, payload := range []string{"", "<S> </S>", "<S>unexpected</S>", "<Nil/>", "<S/><S/>", "<S>"} {
		msg := &messages.Message{Type: messages.MessageTypePublicKeyRequest, Data: []byte(payload)}
		if err := pool.handleSessionKey(t.Context(), msg); !errors.Is(err, ErrProtocolViolation) {
			t.Fatalf("key request %q returned %v", payload, err)
		}
	}
	if pool.sessionCrypto.ready != nil {
		t.Fatal("invalid request started an exchange")
	}
}

func TestNestedSecureHostResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := silentKeyTransport{remoteCloseTransport: &remoteCloseTransport{mockTransport: newMockTransport()}}
		pool := New(tr, uuid.New())
		defer pool.cleanup(StateClosed, nil)
		pool.ResumeOpened()
		pool.StartDispatchLoop()
		secret, err := objects.NewSecureString("test value")
		if err != nil {
			t.Fatal(err)
		}
		defer secret.Clear()
		response := &host.RemoteHostResponse{
			MethodID: host.MethodIDPrompt, CallID: 1,
			ReturnValue: map[string]host.TypedValue{"entry": {TypeName: "System.Security.SecureString", Value: secret}},
		}
		if data, encodeErr := pool.encodeHostResponse(t.Context(), false, response); !errors.Is(encodeErr, serialization.ErrNoSessionKey) || len(data) != 0 {
			t.Fatal("unexpected unprotected reply")
		}
		result := make(chan error, 1)
		var data []byte
		go func() {
			var encodeErr error
			data, encodeErr = pool.encodeHostResponse(t.Context(), true, response)
			result <- encodeErr
		}()
		synctest.Wait()
		msg, err := tr.readMessage()
		if err != nil {
			t.Fatal(err)
		}
		var peer sessionProvider
		rand.Read(peer.key[:])
		defer peer.close()
		reply := sessionKeyReply(t, msg, peer.key[:])
		if keyErr := pool.handleSessionKey(t.Context(), reply); keyErr != nil {
			t.Fatal(keyErr)
		}
		if encodeErr := <-result; encodeErr != nil || !bytes.Contains(data, []byte(`<SS N="V">`)) {
			t.Fatalf("nested secure value missing after key exchange: %v", encodeErr)
		}
	})
}

// Act as the peer using only the public blob observed on the wire.
func sessionKeyReply(t *testing.T, msg *messages.Message, key []byte) *messages.Message {
	t.Helper()
	d := serialization.NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(msg.Data)
	if err != nil || len(values) != 1 || msg.Type != messages.MessageTypePublicKey {
		t.Fatalf("expected PUBLIC_KEY, got %v", err)
	}
	obj, ok := values[0].(*serialization.PSObject)
	if !ok {
		t.Fatal("missing public key object")
	}
	text, _ := psProperty[string](obj, "PublicKey")
	blob, err := base64.StdEncoding.DecodeString(text)
	header := []byte("\x06\x02\x00\x00\x00\xa4\x00\x00RSA1\x00\x08\x00\x00\x01\x00\x01\x00")
	if err != nil || len(blob) != len(header)+256 || !bytes.HasPrefix(blob, header) {
		t.Fatal("invalid public key blob")
	}
	modulus := blob[len(header):]
	slices.Reverse(modulus)
	public := rsa.PublicKey{E: 65537, N: new(big.Int).SetBytes(modulus)}
	//nolint:staticcheck // MS-PSRP requires the CryptoAPI SIMPLEBLOB wire format.
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, &public, key)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(wrapped)
	payload := append([]byte{1, 2, 0, 0, 0x10, 0x66, 0, 0, 0, 0xa4, 0, 0}, wrapped...)
	return &messages.Message{Type: messages.MessageTypeEncryptedSessionKey, Data: []byte(
		`<Obj RefId="0"><MS><S N="EncryptedSessionKey">` + base64.StdEncoding.EncodeToString(payload) + `</S></MS></Obj>`,
	)}
}

func checkCredential(t *testing.T, client, peer serialization.EncryptionProvider) {
	t.Helper()
	ss, err := objects.NewSecureString("fixture 🧪")
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Clear()
	s := serialization.NewSerializerWithEncryption(client)
	defer s.Close()
	data, err := s.SerializeRaw(objects.NewPSCredential("example", ss))
	if err != nil || bytes.Contains(data, []byte("fixture")) || !bytes.Contains(data, []byte(`<SS N="Password">`)) {
		t.Fatalf("encode protected credential: %v", err)
	}
	d := serialization.NewDeserializerWithEncryption(peer)
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil || len(values) != 1 {
		t.Fatalf("decode protected credential: %v", err)
	}
	obj, ok := values[0].(*serialization.PSObject)
	if !ok || len(obj.TypeNames) == 0 || obj.TypeNames[0] != "System.Management.Automation.PSCredential" ||
		obj.Properties["UserName"] != "example" {
		t.Fatal("expected adapted credential properties")
	}
	password, ok := obj.Properties["Password"].(*objects.SecureString)
	if !ok {
		t.Fatal("expected protected password")
	}
	defer password.Clear()
	plain, err := password.Decrypt()
	defer clear(plain)
	if err != nil || string(plain) != "fixture 🧪" {
		t.Fatal("credential failed peer round trip")
	}
}
