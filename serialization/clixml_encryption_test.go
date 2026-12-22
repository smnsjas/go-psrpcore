package serialization

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
)

// mockEncryptor implements EncryptionProvider for testing.
type mockEncryptor struct{}

func (m *mockEncryptor) Encrypt(data []byte) ([]byte, error) {
	// Simple reverse for testing
	res := make([]byte, len(data))
	for i, b := range data {
		res[len(data)-1-i] = b
	}
	return res, nil
}

func (m *mockEncryptor) Decrypt(data []byte) ([]byte, error) {
	// Simple reverse back
	res := make([]byte, len(data))
	for i, b := range data {
		res[len(data)-1-i] = b
	}
	return res, nil
}

func TestSecureString_Encryption(t *testing.T) {
	// 1. Create mock provider
	provider := &mockEncryptor{}

	// 2. Create Serializer with provider
	ser := NewSerializerWithEncryption(provider)

	// 3. Create SecureString
	ss, err := objects.NewSecureString("secret")
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Clear()
	defer ser.Close()

	// 4. Serialize
	encoded, err := ser.Serialize(ss)
	if err != nil {
		t.Fatalf("Serialize failed: %v", err)
	}

	// Verify output contains SS tag
	if !strings.Contains(string(encoded), "<SS>") {
		t.Errorf("expected <SS> tag, got %s", encoded)
	}

	// Verify encryption was used (mock reverses "secret" -> "terces")
	// "terces" in base64 is "dGVyY2Vz"
	expectedB64 := base64.StdEncoding.EncodeToString([]byte("terces"))
	if !strings.Contains(string(encoded), expectedB64) {
		t.Errorf("expected encrypted content %s, got %s", expectedB64, encoded)
	}

	// 5. Deserializer with provider
	deser := NewDeserializerWithEncryption(provider)
	defer deser.Close()

	// 6. Deserialize
	items, err := deser.Deserialize(encoded)
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}

	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}

	// 7. Verify result
	outSS, ok := items[0].(*objects.SecureString)
	if !ok {
		t.Fatalf("expected *SecureString, got %T", items[0])
	}

	defer outSS.Clear()
	decryptedBytes, err := outSS.Decrypt()
	if err != nil {
		t.Fatalf("outSS.Decrypt failed: %v", err)
	}
	defer clear(decryptedBytes)
	if string(decryptedBytes) != "secret" {
		t.Error("secure value did not round trip")
	}
}

func TestScriptBlock_Serialization(t *testing.T) {
	ser := NewSerializer()
	sb := &objects.ScriptBlock{Text: "Get-Process | Where-Object { $_.Id -eq 1 }"}

	// Serialize
	encoded, err := ser.Serialize(sb)
	if err != nil {
		t.Fatalf("Serialize failed: %v", err)
	}

	// ScriptBlock has its own tag, distinct from signed bytes.
	if !strings.Contains(string(encoded), "<SBK>") {
		t.Errorf("expected <SBK> tag, got %s", encoded)
	}
	if !strings.Contains(string(encoded), "Get-Process") {
		t.Errorf("expected script text, got %s", encoded)
	}

	// Deserialize
	deser := NewDeserializer()
	items, err := deser.Deserialize(encoded)
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}

	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}

	outSB, ok := items[0].(*objects.ScriptBlock)
	if !ok {
		t.Fatalf("expected *ScriptBlock, got %T", items[0])
	}

	if outSB.Text != sb.Text {
		t.Errorf("expected '%s', got '%s'", sb.Text, outSB.Text)
	}
}

func TestSecureValuesWithoutProvider(t *testing.T) {
	ss, err := objects.NewSecureString("fixture value")
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Clear()
	s := NewSerializer()
	defer s.Close()
	for _, v := range []any{ss, objects.NewPSCredential("fixture user", ss)} {
		data, encodeErr := s.SerializeRaw(v)
		if len(data) != 0 || !errors.Is(encodeErr, ErrNoSessionKey) {
			t.Errorf("unprotected %T: %v", v, encodeErr)
		}
	}
	d := NewDeserializer()
	defer d.Close()
	if _, decodeErr := d.Deserialize([]byte(`<SS>AA==</SS>`)); !errors.Is(decodeErr, ErrNoSessionKey) {
		t.Error("no session error on read")
	}
}

func TestClearedSecureValueFails(t *testing.T) {
	ss, err := objects.NewSecureString("")
	if err != nil {
		t.Fatal(err)
	}
	s := NewSerializerWithEncryption(&mockEncryptor{})
	defer s.Close()
	if _, encodeErr := s.SerializeRaw(ss); encodeErr != nil {
		t.Fatalf("empty secure value: %v", encodeErr)
	}
	ss.Clear()
	if _, encodeErr := s.SerializeRaw(ss); encodeErr == nil {
		t.Error("cleared secure value was sent")
	}
}
