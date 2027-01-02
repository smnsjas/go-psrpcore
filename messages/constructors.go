package messages

import (
	"fmt"
	"strconv"

	"github.com/google/uuid"
)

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
// Supply serialized pool limits or a serialized empty string for a single runspace.
func NewConnectRunspacePool(runspaceID uuid.UUID, data []byte) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeConnectRunspacePool,
		RunspaceID:  runspaceID,
		PipelineID:  uuid.Nil,
		Data:        data,
	}
}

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

// NewSetMaxRunspaces creates a SET_MAX_RUNSPACES message (MS-PSRP 2.2.2.6).
func NewSetMaxRunspaces(runspaceID uuid.UUID, callID int64, count int32) (*Message, error) {
	return newRunspaceLimit(runspaceID, callID, count, MessageTypeSetMaxRunspaces)
}

// NewSetMinRunspaces creates a SET_MIN_RUNSPACES message (MS-PSRP 2.2.2.7).
func NewSetMinRunspaces(runspaceID uuid.UUID, callID int64, count int32) (*Message, error) {
	return newRunspaceLimit(runspaceID, callID, count, MessageTypeSetMinRunspaces)
}

func newRunspaceLimit(runspaceID uuid.UUID, callID int64, count int32, kind MessageType) (*Message, error) {
	if count < 1 {
		return nil, fmt.Errorf("runspace count must be positive, got %d", count)
	}
	const prefix = `<Obj RefId="0"><MS><I64 N="ci">`
	middle := `</I64><I32 N="MaxRunspaces">`
	if kind == MessageTypeSetMinRunspaces {
		middle = `</I64><I32 N="MinRunspaces">`
	}
	const suffix = `</I32></MS></Obj>`
	// Allow 20 characters for an int64 and 10 for a positive int32.
	data := make([]byte, 0, len(prefix)+20+len(middle)+10+len(suffix))
	data = append(data, prefix...)
	data = strconv.AppendInt(data, callID, 10)
	data = append(data, middle...)
	data = strconv.AppendInt(data, int64(count), 10)
	data = append(data, suffix...)
	return &Message{Destination: DestinationServer, Type: kind, RunspaceID: runspaceID, Data: data}, nil
}

// NewGetAvailableRunspaces creates a GET_AVAILABLE_RUNSPACES message.
// This message queries the server for the number of available runspaces.
// MS-PSRP 2.2.2.11 specifies one signed 64-bit call ID and no type names.
func NewGetAvailableRunspaces(runspaceID uuid.UUID, callID int64) *Message {
	return newRunspaceCall(runspaceID, callID, MessageTypeGetAvailableRunspaces)
}

// NewResetRunspaceState creates a RESET_RUNSPACE_STATE message for PSRP 2.3 or later (MS-PSRP 2.2.2.31).
func NewResetRunspaceState(runspaceID uuid.UUID, callID int64) *Message {
	return newRunspaceCall(runspaceID, callID, MessageTypeResetRunspaceState)
}

func newRunspaceCall(runspaceID uuid.UUID, callID int64, kind MessageType) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        kind,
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
