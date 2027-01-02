package runspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/smnsjas/go-psrpcore/messages"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// One exchange belongs to one authenticated pool, including all its pipelines.
// Only the dispatch loop installs a key. No lock is held during transport I/O.
type sessionCrypto struct {
	mu       sync.Mutex
	ready    chan struct{}
	private  *rsa.PrivateKey
	provider *sessionProvider
	err      error
	closed   bool
}

// EncryptionProvider returns nil until the server supplies a session key.
// A retained provider stops working when the pool is closed.
func (p *Pool) EncryptionProvider() serialization.EncryptionProvider {
	s := &p.sessionCrypto
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.provider == nil {
		return nil
	}
	return s.provider
}

// ExchangeSessionKey negotiates the MS-PSRP SecureString key over an already
// authenticated connection. Concurrent callers share one exchange. A caller
// may abandon its wait without canceling the pool's other users.
func (p *Pool) ExchangeSessionKey(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.RLock()
	active := p.state == StateOpened && p.cancelDispatch != nil
	p.mu.RUnlock()
	if !active {
		return ErrNotOpen
	}
	ready := p.startExchange()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
		s := &p.sessionCrypto
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.err
	}
}

func (p *Pool) startExchange() <-chan struct{} {
	s := &p.sessionCrypto
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready == nil {
		s.ready = make(chan struct{})
		if s.closed {
			close(s.ready)
		} else {
			go p.sendPublicKey()
		}
	}
	return s.ready
}

func (p *Pool) sendPublicKey() {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		p.sessionCrypto.finish(nil, err)
		return
	}
	// CryptoAPI PUBLICKEYBLOB: RSA key exchange, 2048 bits, exponent 65537.
	blob := []byte{6, 2, 0, 0, 0, 0xa4, 0, 0, 'R', 'S', 'A', '1', 0, 8, 0, 0, 1, 0, 1, 0}
	modulus := key.N.Bytes()
	slices.Reverse(modulus)
	blob = append(blob, modulus...)
	data := []byte(`<Obj RefId="0"><MS><S N="PublicKey">` + base64.StdEncoding.EncodeToString(blob) + `</S></MS></Obj>`)
	s := &p.sessionCrypto
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.private = key
	s.mu.Unlock()
	msg := &messages.Message{
		Type: messages.MessageTypePublicKey, Destination: messages.DestinationServer,
		RunspaceID: p.id, Data: data,
	}
	// MS-PSRP 3.1.6 gives the entire transfer one minute. The transport may
	// wait for a write acknowledgment after the server receives PUBLIC_KEY.
	ctx, cancel := context.WithTimeout(p.ctx, time.Minute)
	defer cancel()
	if err := p.SendMessage(ctx, msg); err != nil && ctx.Err() == nil {
		s.finish(nil, err)
		return
	}
	select {
	case <-s.ready:
	case <-ctx.Done():
		if p.ctx.Err() == nil {
			p.expireSessionKey()
		}
	}
}

func (p *Pool) expireSessionKey() {
	s := &p.sessionCrypto
	s.mu.Lock()
	if s.private == nil { // The receiver already claimed the key or the pool closed.
		s.mu.Unlock()
		return
	}
	s.private = nil
	s.err = fmt.Errorf("PSRP session key transfer: %w", context.DeadlineExceeded)
	close(s.ready)
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
	defer cancel()
	if err := p.Close(ctx); err != nil {
		p.logWarn("Failed to close pool after session key timeout (%T)", err)
	}
}

func (p *Pool) handleSessionKey(_ context.Context, msg *messages.Message) error {
	if msg.Type == messages.MessageTypePublicKeyRequest {
		d := serialization.NewDeserializer()
		defer d.Close()
		values, err := d.Deserialize(msg.Data)
		if err != nil || len(values) != 1 || values[0] != "" {
			return fmt.Errorf("%w: expected an empty string in PUBLIC_KEY_REQUEST", ErrProtocolViolation)
		}
		p.startExchange()
		return nil
	}
	s := &p.sessionCrypto
	s.mu.Lock()
	private := s.private
	s.private = nil
	s.mu.Unlock()
	if private == nil {
		return errors.New("unexpected PSRP session key")
	}
	provider, err := decodeSessionKey(private, msg.Data)
	s.finish(provider, err)
	return err
}

func decodeSessionKey(private *rsa.PrivateKey, data []byte) (*sessionProvider, error) {
	invalid := errors.New("invalid PSRP session key")
	d := serialization.NewDeserializer()
	defer d.Close()
	vals, err := d.Deserialize(data)
	if err != nil || len(vals) != 1 {
		return nil, invalid
	}
	obj, ok := vals[0].(*serialization.PSObject)
	if !ok {
		return nil, invalid
	}
	val, _ := obj.Get("EncryptedSessionKey")
	encoded, ok := val.(string)
	if !ok {
		return nil, invalid
	}
	blob, err := base64.StdEncoding.DecodeString(encoded)
	// CryptoAPI SIMPLEBLOB: AES-256 key wrapped for RSA key exchange.
	header := []byte{1, 2, 0, 0, 0x10, 0x66, 0, 0, 0, 0xa4, 0, 0}
	if err != nil || len(blob) != len(header)+private.Size() || !bytes.HasPrefix(blob, header) {
		return nil, invalid
	}
	ciphertext := blob[len(header):]
	slices.Reverse(ciphertext)
	provider := &sessionProvider{}
	// MS-PSRP 2.3 requires the legacy session-key encoding. Use the standard
	// library's session-key API with a random fallback and uniform failure.
	rand.Read(provider.key[:])
	//nolint:staticcheck // MS-PSRP 2.3 only supports PKCS#1 v1.5 for this authenticated exchange.
	if err := rsa.DecryptPKCS1v15SessionKey(rand.Reader, private, ciphertext, provider.key[:]); err != nil {
		provider.close()
		return nil, invalid
	}
	return provider, nil
}

func (s *sessionCrypto) finish(provider *sessionProvider, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.err != nil || s.provider != nil {
		if provider != nil {
			provider.close()
		}
		return
	}
	s.private = nil
	s.err = err
	s.provider = provider
	close(s.ready)
}

func (s *sessionCrypto) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.private = nil
	if s.provider != nil {
		s.provider.close()
		s.provider = nil
	} else if s.ready != nil && s.err == nil {
		close(s.ready)
	}
	if s.err == nil {
		s.err = ErrNotOpen
	}
}
