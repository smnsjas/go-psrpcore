package objects

import (
	"fmt"
	"testing"
)

func TestSecureString(t *testing.T) {
	t.Parallel()

	// given: a plaintext password
	plaintext := "MySecretPassword"

	// when: creating a SecureString
	ss, err := NewSecureString(plaintext)

	// then: creation succeeds and encrypted bytes are available
	if err != nil {
		t.Fatalf("NewSecureString failed: %v", err)
	}
	if ss.EncryptedBytes() == nil {
		t.Error("EncryptedBytes returned nil")
	}

	for _, format := range []string{"%v", "%#v", "%+v", "%x"} {
		if fmt.Sprintf(format, ss) != "[SecureString]" {
			t.Errorf("secure value exposed by %s", format)
		}
	}
	// when: decrypting the SecureString
	decrypted, err := ss.Decrypt()

	// then: decrypted value matches original plaintext
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if string(decrypted) != plaintext {
		t.Error("decrypted value changed")
	}
	clear(decrypted)

	// when: clearing the SecureString
	ss.Clear()

	// The key is unavailable after Clear.
	_, err = ss.Decrypt()
	if err == nil {
		t.Error("Decrypt should fail after Clear")
	}
}

func TestSecureStringStorage(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "test 🎯\x00"} {
		ss, err := NewSecureString(value)
		if err != nil {
			t.Fatal(err)
		}
		// A copy of the nonce-prefixed ciphertext must not alias storage.
		stored := ss.EncryptedBytes()
		if len(stored) != 12+len(value)+16 {
			t.Fatal("unexpected size of locally protected value")
		}
		clear(stored)
		plain, err := ss.Decrypt()
		ss.Clear()
		ss.Clear()
		if err != nil || string(plain) != value {
			t.Error("local round trip failed")
		}
		clear(plain)
		if len(ss.EncryptedBytes()) != 0 {
			t.Error("Clear retained encrypted data")
		}
	}
}

func TestNewSecureStringFromEncrypted(t *testing.T) {
	t.Parallel()
	originalData := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	ss := NewSecureStringFromEncrypted(originalData)
	if _, err := ss.Decrypt(); err == nil {
		t.Fatal("opaque input was treated as locally protected data")
	}

	encrypted := ss.EncryptedBytes()
	if string(encrypted) != string(originalData) {
		t.Error("NewSecureStringFromEncrypted data mismatch")
	}

	// Ensure modifying returned bytes doesn't affect internal state
	encrypted[0] = 0xAA
	if ss.EncryptedBytes()[0] == 0xAA {
		t.Error("EncryptedBytes should return a copy")
	}
}

func TestPSCredential(t *testing.T) {
	t.Parallel()
	user := "domain\\user"
	pass := "secret"
	ss, err := NewSecureString(pass)
	if err != nil {
		t.Fatal(err)
	}

	cred := NewPSCredential(user, ss)
	if cred.UserName != user {
		t.Errorf("UserName mismatch: got %q, want %q", cred.UserName, user)
	}
	if cred.Password != ss {
		t.Error("Password pointer mismatch")
	}

	// Test Clear
	cred.Clear()
	// Should clear the underlying SecureString
	_, err = cred.Password.Decrypt()
	if err == nil {
		t.Error("Credential.Clear() did not clear the password (decryption succeeded)")
	}
}

func TestPowerShellDefaults(t *testing.T) {
	t.Parallel()
	ps := NewPowerShell()
	if ps.ApartmentState != 2 || ps.RemoteStreamOptions != 15 || ps.AddToHistory || ps.IsNested || ps.NoInput {
		t.Fatal("unexpected pipeline defaults")
	}
	host := ps.HostInfo
	if host == nil || !host.IsHostNull || !host.IsHostUINull || !host.IsHostRawUINull || !host.UseRunspaceHost {
		t.Fatal("expected a pipeline that uses the runspace host")
	}
}

func TestPowerShellBuilder(t *testing.T) {
	t.Parallel()
	ps := NewPowerShell()
	// Test AddCommand
	ps.AddCommand("Get-Process", false)
	if len(ps.Commands) != 1 {
		t.Fatalf("Expected 1 command, got %d", len(ps.Commands))
	}
	cmd := ps.Commands[0]
	if cmd.Name != "Get-Process" || cmd.IsScript {
		t.Error("Command fields mismatch")
	}

	// Test AddParameter
	ps.AddParameter("Id", 123)

	cmd = ps.Commands[0]
	if len(cmd.Parameters) != 1 {
		t.Fatalf("Expected 1 parameter, got %d", len(cmd.Parameters))
	}
	param := cmd.Parameters[0]
	if param.Name != "Id" || param.Value != 123 {
		t.Error("Parameter fields mismatch")
	}

	ps.AddCommand("$_", true)
	ps.AddParameter("", false)
	last := ps.Commands[1]
	if !last.IsScript || last.MergeMyResult != "None" || last.UseLocalScopeSet ||
		len(ps.Commands[0].Parameters) != 1 || len(last.Parameters) != 1 || last.Parameters[0].Value != false {
		t.Fatal("expected a positional argument on the second command only")
	}

	// Test calling AddParameter on empty command list (should be safe no-op)
	psEmpty := NewPowerShell()
	psEmpty.AddParameter("Foo", "Bar")
	if len(psEmpty.Commands) != 0 {
		t.Error("AddParameter on empty shell verified failed")
	}
}

func TestScriptBlock(t *testing.T) {
	const script = "Write-Host 'Hello'"
	t.Parallel()
	sb := ScriptBlock{Text: script}
	if sb.String() != script {
		t.Errorf("ScriptBlock.String() mismatch: %q", sb.String())
	}
}

func TestCommandMetadata(t *testing.T) {
	const commandName = "Get-Test"
	const parameterName = "Name"
	t.Parallel()
	// Simple struct test
	cm := CommandMetadata{
		Name:        commandName,
		CommandType: 8,
		Parameters: map[string]ParameterMetadata{
			parameterName: {Name: parameterName, Type: "System.String"},
		},
	}
	if cm.Name != commandName {
		t.Error("CommandMetadata struct check failed")
	}
}
