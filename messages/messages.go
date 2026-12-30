// Package messages encodes and decodes PowerShell Remoting Protocol messages.
//
// Each message has a 40-byte header followed by a type-specific payload.
// PowerShell writes the destination and message type as little-endian uint32
// values, followed by the runspace pool and pipeline IDs in .NET GUID order.
//
// Constructors retain the caller's payload. [Message.Encode] and [Decode]
// return independent storage. Payload serialization and transport fragmentation
// are handled by the serialization and fragments packages.
//
// See MS-PSRP [2.2.1] for the header and [2.2.2] for payloads.
//
// [2.2.1]: https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/497ac440-89fb-4cb3-9cc1-3434c1aa74c3
// [2.2.2]: https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/a6136495-3260-4ff9-a982-7edf7ec95af2
package messages

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// Destination indicates whether a message is for the client or server.
type Destination uint32

const (
	// DestinationClient indicates the message is for the client.
	DestinationClient Destination = 1
	// DestinationServer indicates the message is for the server.
	DestinationServer Destination = 2
)

// HeaderSize is the message header size in bytes.
const HeaderSize = 40 // 4 (Destination) + 4 (MessageType) + 16 (RPID) + 16 (PID)

var (
	// ErrInvalidMessage is retained for compatibility. Short headers return ErrMessageTooShort.
	ErrInvalidMessage = errors.New("invalid PSRP message")
	// ErrMessageTooShort is returned when message is smaller than header size.
	ErrMessageTooShort = errors.New("message too short")
)

// Message represents a PSRP message.
type Message struct {
	Destination Destination
	Type        MessageType
	RunspaceID  uuid.UUID
	PipelineID  uuid.UUID
	Data        []byte // Type-specific payload, which can be empty.
}

// Encode returns a new PSRP header and a copy of the payload.
func (m *Message) Encode() ([]byte, error) {
	buf := make([]byte, HeaderSize+len(m.Data))
	binary.LittleEndian.PutUint32(buf[:4], uint32(m.Destination))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(m.Type))
	copyGUID(buf[8:24], m.RunspaceID[:])
	copyGUID(buf[24:HeaderSize], m.PipelineID[:])
	copy(buf[HeaderSize:], m.Data)
	return buf, nil
}

// Decode reads a complete PSRP message and copies its payload. The caller can
// reuse data immediately. Destination and message type are preserved as sent.
// Session-specific identity and routing checks belong to the receiver.
func Decode(data []byte) (*Message, error) {
	m, err := DecodeView(data)
	if err != nil {
		return nil, err
	}
	m.Data = bytes.Clone(m.Data)
	return m, nil
}

// DecodeView reads a complete message whose payload shares storage with data.
// Keep data unchanged while the message is in use. Use [Decode] if the input
// buffer will be reused or returned to a pool.
func DecodeView(data []byte) (*Message, error) {
	if len(data) < HeaderSize {
		return nil, fmt.Errorf("%w: got %d bytes, need at least %d", ErrMessageTooShort, len(data), HeaderSize)
	}

	m := &Message{
		Destination: Destination(binary.LittleEndian.Uint32(data[:4])),
		Type:        MessageType(binary.LittleEndian.Uint32(data[4:8])),
	}
	copyGUID(m.RunspaceID[:], data[8:24])
	copyGUID(m.PipelineID[:], data[24:HeaderSize])
	if len(data) > HeaderSize {
		m.Data = slices.Clip(data[HeaderSize:])
	}
	return m, nil
}

// copyGUID converts between UUID and .NET GUID byte order in either direction.
// Only the first three fields change byte order.
func copyGUID(dst, src []byte) {
	binary.LittleEndian.PutUint32(dst[:4], binary.BigEndian.Uint32(src[:4]))
	binary.LittleEndian.PutUint16(dst[4:6], binary.BigEndian.Uint16(src[4:6]))
	binary.LittleEndian.PutUint16(dst[6:8], binary.BigEndian.Uint16(src[6:8]))
	copy(dst[8:16], src[8:16])
}
