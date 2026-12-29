package serialization

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"

	"github.com/smnsjas/go-psrpcore/objects"
)

// ErrNoSessionKey prevents a process-local encrypted value being sent to a peer.
var ErrNoSessionKey = errors.New("PSRP secure values require a negotiated session key")

func (s *Serializer) serializeSecureStringFast(val *objects.SecureString, name *string) error {
	if s.encryptor == nil {
		return ErrNoSessionKey
	}
	if val == nil {
		return errors.New("missing secure string")
	}
	plain, err := val.Decrypt()
	if err != nil {
		return errors.New("secure string is unavailable")
	}
	defer clear(plain)
	wire, err := s.encryptor.Encrypt(plain)
	if err != nil {
		return fmt.Errorf("protect secure string: %w", err)
	}
	defer clear(wire)
	s.buf.WriteString("<SS")
	s.writeNameAttr(name)
	s.buf.WriteByte('>')
	s.buf.WriteString(base64.StdEncoding.EncodeToString(wire))
	s.buf.WriteString("</SS>")
	return nil
}

func (d *Deserializer) deserializeSecureString(se xml.StartElement) (*objects.SecureString, error) {
	if d.decryptor == nil {
		return nil, ErrNoSessionKey
	}
	var text string
	if err := d.dec.DecodeElement(&text, &se); err != nil {
		return nil, fmt.Errorf("decode secure string: %w", err)
	}
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, errors.New("invalid secure string encoding")
	}
	defer clear(data)
	plain, err := d.decryptor.Decrypt(data)
	if err != nil {
		return nil, fmt.Errorf("unprotect secure string: %w", err)
	}
	defer clear(plain)
	return objects.NewSecureString(string(plain))
}

func (s *Serializer) serializeCredential(val *objects.PSCredential, name *string) error {
	if s.encryptor == nil {
		return ErrNoSessionKey
	}
	if val == nil || val.Password == nil {
		return errors.New("credential requires a password")
	}
	return s.serializePSObject(&PSObject{
		TypeNames:  []string{"System.Management.Automation.PSCredential", "System.Object"},
		Properties: map[string]any{"UserName": val.UserName, "Password": val.Password},
	}, name)
}
