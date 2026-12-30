package objects

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
)

// PSCredential represents a PowerShell PSCredential object.
type PSCredential struct {
	UserName string
	Password *SecureString
}

// NewPSCredential creates a new PSCredential.
func NewPSCredential(userName string, password *SecureString) *PSCredential {
	return &PSCredential{
		UserName: userName,
		Password: password,
	}
}

// Clear clears the shared password. It leaves UserName unchanged.
func (c *PSCredential) Clear() {
	if c.Password != nil {
		c.Password.Clear()
	}
}

// SecureString represents an encrypted string for sensitive data.
// The local representation is process-specific and must never be sent as CLIXML.
// A SecureString must not be copied after first use.
type SecureString struct {
	mu        sync.RWMutex
	encrypted []byte
	key       []byte
}

// Format prevents formatting verbs (including %#v) from disclosing the local key.
func (*SecureString) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "[SecureString]") }

// NewSecureString protects a local copy of plaintext. The caller's string
// is unchanged. Call Clear when the protected copy is no longer needed.
func NewSecureString(plaintext string) (*SecureString, error) {
	ss := &SecureString{key: make([]byte, 32)}
	if _, err := rand.Read(ss.key); err != nil {
		return nil, fmt.Errorf("generate encryption key: %w", err)
	}
	gcm, err := ss.localCipher()
	if err != nil {
		clear(ss.key)
		return nil, err
	}
	// Reserve the ciphertext and tag after the random nonce in a single buffer.
	nonce := make([]byte, gcm.NonceSize(), gcm.NonceSize()+len(plaintext)+gcm.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		clear(ss.key)
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	plain := []byte(plaintext)
	ss.encrypted = gcm.Seal(nonce, nonce, plain, nil)
	clear(plain)
	return ss, nil
}

func (s *SecureString) localCipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Decrypt returns the plaintext value.
// The caller should clear the returned slice when done.
func (s *SecureString) Decrypt() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.key) == 0 || len(s.encrypted) == 0 {
		return nil, errors.New("secure string is unavailable")
	}

	gcm, err := s.localCipher()
	if err != nil {
		return nil, err
	}
	n := gcm.NonceSize()
	if len(s.encrypted) < n {
		return nil, io.ErrUnexpectedEOF
	}
	return gcm.Open(nil, s.encrypted[:n], s.encrypted[n:], nil)
}

// NewSecureStringFromEncrypted creates a SecureString from already encrypted bytes.
// It retains opaque data for EncryptedBytes only. It cannot recover a local key.
//
// Deprecated: Use NewSecureString or a session-aware CLIXML deserializer.
func NewSecureStringFromEncrypted(encrypted []byte) *SecureString {
	// Copy buffer to avoid retaining reference
	buf := make([]byte, len(encrypted))
	copy(buf, encrypted)
	return &SecureString{
		encrypted: buf,
	}
}

// EncryptedBytes returns the raw encrypted bytes.
// This is not the wire representation.
func (s *SecureString) EncryptedBytes() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	buf := make([]byte, len(s.encrypted))
	copy(buf, s.encrypted)
	return buf
}

// Clear erases the stored key and ciphertext. It does not affect prior copies.
func (s *SecureString) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.encrypted)
	clear(s.key)
	s.key = nil
	s.encrypted = nil
}
