package runspace

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/smnsjas/go-psrpcore/serialization"
)

// MS-PSRP SecureString uses UTF-16LE and padded CBC with an all-zero IV.
// This legacy encoding is specific to PSRP and requires an authenticated,
// integrity-protected transport. It does not replace transport encryption.
type sessionProvider struct {
	mu     sync.RWMutex
	key    [32]byte
	closed bool
}

func (*sessionProvider) Format(w fmt.State, _ rune) {
	_, _ = io.WriteString(w, "[PSRP session provider]")
}

func (s *sessionProvider) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.key[:])
	s.closed = true
}

func (s *sessionProvider) Encrypt(plain []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, serialization.ErrNoSessionKey
	}
	if !utf8.Valid(plain) {
		return nil, errors.New("invalid UTF-8 secure string")
	}
	block, err := aes.NewCipher(s.key[:])
	if err != nil {
		return nil, err
	}
	units := utf16.Encode([]rune(string(plain)))
	defer clear(units)
	n := len(units) * 2
	pad := aes.BlockSize - n%aes.BlockSize
	data := make([]byte, n+pad)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(data[2*i:], unit)
	}
	for i := n; i < len(data); i++ {
		data[i] = byte(pad)
	}
	var iv [aes.BlockSize]byte
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(data, data) // #nosec G407 -- MS-PSRP mandates zero IV.
	return data, nil
}

var errInvalidSecureValue = errors.New("invalid PSRP secure value")

func (s *sessionProvider) Decrypt(data []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, serialization.ErrNoSessionKey
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errInvalidSecureValue
	}
	block, err := aes.NewCipher(s.key[:])
	if err != nil {
		return nil, err
	}
	decoded := make([]byte, len(data))
	defer clear(decoded)
	var iv [aes.BlockSize]byte
	cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(decoded, data)
	n, ok := unpaddedLength(decoded)
	if !ok || n%2 != 0 {
		return nil, errInvalidSecureValue
	}
	units := make([]uint16, n/2)
	defer clear(units)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(decoded[2*i:])
	}
	runes := utf16.Decode(units)
	defer clear(runes)
	return []byte(string(runes)), nil
}

// Check the complete final block before accepting the PKCS#7 padding.
func unpaddedLength(data []byte) (int, bool) {
	pad := int(data[len(data)-1])
	valid := subtle.ConstantTimeLessOrEq(1, pad) & subtle.ConstantTimeLessOrEq(pad, aes.BlockSize)
	for i := 1; i <= aes.BlockSize; i++ {
		within := subtle.ConstantTimeLessOrEq(i, pad)
		equal := subtle.ConstantTimeByteEq(data[len(data)-i], data[len(data)-1])
		valid &= subtle.ConstantTimeSelect(within, equal, 1)
	}
	return len(data) - pad, valid == 1
}
