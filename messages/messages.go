// Package messages defines the 41 PSRP message types and their encoding/decoding.
//
// PSRP messages are the core unit of communication in the protocol. Each message
// has a type, destination (client or server), and associated runspace/pipeline IDs.
//
// # Message Structure
//
// All PSRP messages share a common header:
//
//	┌─────────────────────────────────────────────────────────┐
//	│  Destination (4 bytes) - 1=Client, 2=Server            │
//	├─────────────────────────────────────────────────────────┤
//	│  MessageType (4 bytes)                                  │
//	├─────────────────────────────────────────────────────────┤
//	│  RPID (16 bytes) - RunspacePool ID (GUID)              │
//	├─────────────────────────────────────────────────────────┤
//	│  PID (16 bytes) - Pipeline ID (GUID)                   │
//	├─────────────────────────────────────────────────────────┤
//	│  Data (variable) - CLIXML encoded payload              │
//	└─────────────────────────────────────────────────────────┘
//
// # Byte Order (Endianness)
//
// All multi-byte integer fields in PSRP message headers use LITTLE-ENDIAN byte order.
// This follows the .NET GUID/structure serialization convention used by PowerShell.
//
// While MS-PSRP does not explicitly document the byte order for message headers,
// several factors confirm little-endian is correct:
//
//   - MS-PSRP Section 2.2.5.2 explicitly specifies little-endian for PUBLIC_KEY message
//   - .NET's System.Guid serialization uses little-endian (mixed-endian) format
//   - PowerShell is primarily a Windows/.NET technology where little-endian is standard
//   - The reference Python implementation (psrpcore) uses little-endian throughout
//
// GUIDs (RPID/PID) use the .NET GUID serialization format (RFC 4122 mixed-endian):
//   - First 3 components (time-low, time-mid, time-hi) are little-endian
//   - Last 2 components (clock-seq, node) are big-endian
//
// IMPORTANT: This differs from fragment headers, which use big-endian (MS-PSRP 2.2.4).
// The endianness difference exists because:
//   - Fragments are the transport layer (network-facing) - BIG-ENDIAN
//   - Messages are the application layer (.NET/Windows-facing) - LITTLE-ENDIAN
//
// Reference: MS-PSRP Section 2.2.1 (Messages), Section 2.2.5.2 (PUBLIC_KEY)
//
// # Message Categories
//
// Messages are grouped by functionality:
//
//   - Session messages: Capability exchange, key negotiation
//   - Runspace messages: Pool creation, state changes
//   - Pipeline messages: Command execution, output streaming
//   - Host messages: Interactive callbacks to the client
//
// # Reference
//
// MS-PSRP Section 2.2.1: https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package messages

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"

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

// MessageType identifies the type of PSRP message.
type MessageType uint32

// Session and capability message types.
// Reference: MS-PSRP Section 2.2.1
const (
	// Session capability exchange - MS-PSRP 2.2.5.1
	MessageTypeSessionCapability MessageType = 0x00010002
	// Runspace pool initialization - MS-PSRP 2.2.2.1
	MessageTypeInitRunspacePool MessageType = 0x00010004
	// Public key for encryption - MS-PSRP 2.2.5.2
	MessageTypePublicKey MessageType = 0x00010005
	// Encrypted session key - MS-PSRP 2.2.5.3
	MessageTypeEncryptedSessionKey MessageType = 0x00010006
	// Request for public key - MS-PSRP 2.2.5.4
	MessageTypePublicKeyRequest MessageType = 0x00010007
	// Connect to existing runspace pool - MS-PSRP 2.2.2.9
	MessageTypeConnectRunspacePool MessageType = 0x00010008
	// Runspace pool state change - MS-PSRP 2.2.2.2
	MessageTypeRunspacePoolState MessageType = 0x00021005
	// Disconnect runspace pool (Hypothetical/Extension)
	MessageTypeDisconnectRunspacePool MessageType = 0x0001000C
)

// Runspace pool management message types.
// Reference: MS-PSRP Section 2.2.2
const (
	// Set maximum runspaces - MS-PSRP 2.2.2.3
	MessageTypeSetMaxRunspaces MessageType = 0x00021002
	// Set minimum runspaces - MS-PSRP 2.2.2.4
	MessageTypeSetMinRunspaces MessageType = 0x00021003
	// Runspace availability notification - MS-PSRP 2.2.2.5
	MessageTypeRunspaceAvailability MessageType = 0x00021004
	// Get available runspaces - MS-PSRP 2.2.2.6
	MessageTypeGetAvailableRunspaces MessageType = 0x00021007
	// User event - MS-PSRP 2.2.2.7
	MessageTypeUserEvent MessageType = 0x00021008
	// Application private data - MS-PSRP 2.2.2.8
	MessageTypeApplicationPrivate MessageType = 0x00021009
	// Get command metadata - MS-PSRP 2.2.3.1
	MessageTypeGetCommandMetadata MessageType = 0x0002100A
	// Runspace pool initialization data - MS-PSRP 2.2.2.10
	MessageTypeRunspacePoolInitData MessageType = 0x0002100B
	// Reset runspace state - MS-PSRP 2.2.2.11
	MessageTypeResetRunspaceState MessageType = 0x0002100C
)

// Host callback message types.
// Reference: MS-PSRP Section 2.2.4
const (
	// Runspace pool host call - MS-PSRP 2.2.4.1
	MessageTypeRunspaceHostCall MessageType = 0x00021100
	// Runspace pool host response - MS-PSRP 2.2.4.2
	MessageTypeRunspaceHostResponse MessageType = 0x00021101
)

// Pipeline message types.
// Reference: MS-PSRP Section 2.2.3
const (
	// Create pipeline - MS-PSRP 2.2.3.2
	MessageTypeCreatePipeline MessageType = 0x00021006
	// MessageTypeSignal is a legacy, unassigned message type.
	// Deprecated: stop operations use a transport signal rather than a PSRP message.
	MessageTypeSignal MessageType = 0x00041001
	// Pipeline input data - MS-PSRP 2.2.3.3
	MessageTypePipelineInput MessageType = 0x00041002
	// End of pipeline input - MS-PSRP 2.2.3.4
	MessageTypeEndOfPipelineInput MessageType = 0x00041003
	// Pipeline output data - MS-PSRP 2.2.3.5
	MessageTypePipelineOutput MessageType = 0x00041004
	// Error record - MS-PSRP 2.2.3.6
	MessageTypeErrorRecord MessageType = 0x00041005
	// Pipeline state - MS-PSRP 2.2.3.7
	MessageTypePipelineState MessageType = 0x00041006
	// Debug record - MS-PSRP 2.2.3.8
	MessageTypeDebugRecord MessageType = 0x00041007
	// Verbose record - MS-PSRP 2.2.3.9
	MessageTypeVerboseRecord MessageType = 0x00041008
	// Warning record - MS-PSRP 2.2.3.10
	MessageTypeWarningRecord MessageType = 0x00041009
	// Progress record - MS-PSRP 2.2.3.11
	MessageTypeProgressRecord MessageType = 0x00041010
	// Information record - MS-PSRP 2.2.3.12
	MessageTypeInformationRecord MessageType = 0x00041011
	// Pipeline host call - MS-PSRP 2.2.4.3
	MessageTypePipelineHostCall MessageType = 0x00041100
	// Pipeline host response - MS-PSRP 2.2.4.4
	MessageTypePipelineHostResponse MessageType = 0x00041101
)

// HeaderSize is the message header size in bytes.
const HeaderSize = 40 // 4 (Destination) + 4 (MessageType) + 16 (RPID) + 16 (PID)

var (
	// ErrInvalidMessage is returned when a message cannot be decoded.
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
	Data        []byte // CLIXML encoded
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
		m.Data = bytes.Clone(data[HeaderSize:])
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

// Helper functions for creating specific message types

// NewSessionCapability creates a SESSION_CAPABILITY message.
// capabilities should be a serialized PSObject with protocol version and other capabilities.
func NewSessionCapability(runspaceID uuid.UUID, capabilities []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeSessionCapability,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        capabilities,
	}
}

// NewInitRunspacePool creates an INIT_RUNSPACEPOOL message.
// data should contain minRunspaces and maxRunspaces as CLIXML.
func NewInitRunspacePool(runspaceID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeInitRunspacePool,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

// NewConnectRunspacePool creates a CONNECT_RUNSPACEPOOL message.
// data typically contains the same Min/Max runspaces info as Init,
// but for reconnection it might be empty or specific to the session being reconnected.
func NewConnectRunspacePool(runspaceID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeConnectRunspacePool,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

// RunspacePoolState is the wire value of RunspaceState (MS-PSRP 2.2.3.4).
// Values after Broken differ from the PowerShell SDK's local pool states.
type RunspacePoolState int32

// RunspacePoolState constants represent the state of a runspace pool.
const (
	RunspacePoolStateBeforeOpen           RunspacePoolState = 0
	RunspacePoolStateOpening              RunspacePoolState = 1
	RunspacePoolStateOpened               RunspacePoolState = 2
	RunspacePoolStateClosed               RunspacePoolState = 3
	RunspacePoolStateClosing              RunspacePoolState = 4
	RunspacePoolStateBroken               RunspacePoolState = 5
	RunspacePoolStateNegotiationSent      RunspacePoolState = 6
	RunspacePoolStateNegotiationSucceeded RunspacePoolState = 7
	RunspacePoolStateConnecting           RunspacePoolState = 8
	RunspacePoolStateDisconnected         RunspacePoolState = 9
)

// NewRunspacePoolStateMessage creates a RUNSPACEPOOL_STATE message.
// Empty data encodes state. Nonempty data supplies the complete payload,
// including any ExceptionAsErrorRecord, and takes precedence over state.
func NewRunspacePoolStateMessage(runspaceID uuid.UUID, state RunspacePoolState, data []byte) *Message {
	if len(data) == 0 {
		data = integerPayload(`<Obj RefId="0"><MS><I32 N="RunspaceState">`, int64(state), `</I32></MS></Obj>`)
	}
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypeRunspacePoolState,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

// NewCreatePipeline creates a CREATE_PIPELINE message.
// data should contain the command/script to execute as CLIXML.
func NewCreatePipeline(runspaceID, pipelineID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeCreatePipeline,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}

// NewPipelineOutput creates a PIPELINE_OUTPUT message.
func NewPipelineOutput(runspaceID, pipelineID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypePipelineOutput,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}

// NewGetCommandMetadata creates a GET_COMMAND_METADATA message for a new pipeline.
// The returned message's PipelineID identifies the command and its replies.
func NewGetCommandMetadata(runspaceID uuid.UUID, data []byte) *Message {
	return NewCommandMetadataRequest(runspaceID, uuid.New(), data)
}

// NewCommandMetadataRequest creates a GET_COMMAND_METADATA message for pipelineID.
func NewCommandMetadataRequest(runspaceID, pipelineID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeGetCommandMetadata,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}

// NewGetAvailableRunspaces creates a GET_AVAILABLE_RUNSPACES message.
// This message queries the server for the number of available runspaces.
// MS-PSRP 2.2.2.11 specifies one signed 64-bit call ID and no type names.
func NewGetAvailableRunspaces(runspaceID uuid.UUID, callID int64) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeGetAvailableRunspaces,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        integerPayload(`<Obj RefId="0"><MS><I64 N="ci">`, callID, `</I64></MS></Obj>`),
	}
}

// integerPayload inserts a signed decimal value between fixed CLIXML fragments.
func integerPayload(prefix string, value int64, suffix string) []byte {
	const maxInt64Len = 20 // Sign and 19 decimal digits.
	data := make([]byte, 0, len(prefix)+maxInt64Len+len(suffix))
	data = append(data, prefix...)
	data = strconv.AppendInt(data, value, 10)
	return append(data, suffix...)
}

// PipelineState represents the state of a pipeline.
// These values correspond to the PSInvocationState enum defined in MS-PSRP Section 2.2.3.9.
type PipelineState int32

const (
	// PipelineStateNotStarted indicates the pipeline has not been invoked yet.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 0.
	PipelineStateNotStarted PipelineState = 0
	// PipelineStateRunning indicates the pipeline is currently executing.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 1.
	PipelineStateRunning PipelineState = 1
	// PipelineStateStopping indicates the pipeline is in the process of stopping.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 2.
	PipelineStateStopping PipelineState = 2
	// PipelineStateStopped indicates the pipeline has been stopped.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 3.
	PipelineStateStopped PipelineState = 3
	// PipelineStateCompleted indicates the pipeline completed successfully.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 4.
	PipelineStateCompleted PipelineState = 4
	// PipelineStateFailed indicates the pipeline failed with an error.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 5.
	PipelineStateFailed PipelineState = 5
	// PipelineStateDisconnected indicates the pipeline is in disconnected state.
	// MS-PSRP Section 2.2.3.9: PSInvocationState value 6.
	PipelineStateDisconnected PipelineState = 6
)

// NewPipelineState creates a PIPELINE_STATE message.
// Empty data encodes state. Nonempty data supplies the complete payload,
// including any ExceptionAsErrorRecord, and takes precedence over state.
func NewPipelineState(runspaceID, pipelineID uuid.UUID, state PipelineState, data []byte) *Message {
	if len(data) == 0 {
		data = integerPayload(`<Obj RefId="0"><MS><I32 N="PipelineState">`, int64(state), `</I32></MS></Obj>`)
	}
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypePipelineState,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}

// NewErrorRecord creates an ERROR_RECORD message.
func NewErrorRecord(runspaceID, pipelineID uuid.UUID, errorData []byte) *Message {
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypeErrorRecord,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        errorData,
	}
}

// NewPipelineInput creates a PIPELINE_INPUT message.
func NewPipelineInput(runspaceID, pipelineID uuid.UUID, inputData []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypePipelineInput,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        inputData,
	}
}

// NewEndOfPipelineInput creates an END_OF_PIPELINE_INPUT message.
func NewEndOfPipelineInput(runspaceID, pipelineID uuid.UUID) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeEndOfPipelineInput,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        nil,
	}
}

// NewRunspaceHostCall creates a RUNSPACEPOOL_HOST_CALL message.
// data should contain the serialized RemoteHostCall.
func NewRunspaceHostCall(runspaceID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypeRunspaceHostCall,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

// NewRunspaceHostResponse creates a RUNSPACEPOOL_HOST_RESPONSE message.
// data should contain the serialized RemoteHostResponse.
func NewRunspaceHostResponse(runspaceID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeRunspaceHostResponse,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

// NewPipelineHostCall creates a PIPELINE_HOST_CALL message.
// data should contain the serialized RemoteHostCall.
func NewPipelineHostCall(runspaceID, pipelineID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationClient,
		Type:        MessageTypePipelineHostCall,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}

// NewPipelineHostResponse creates a PIPELINE_HOST_RESPONSE message.
// data should contain the serialized RemoteHostResponse.
func NewPipelineHostResponse(runspaceID, pipelineID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypePipelineHostResponse,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        data,
	}
}
