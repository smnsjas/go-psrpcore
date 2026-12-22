package messages

import "github.com/google/uuid"

// NewSignal constructs the legacy synthetic signal message.
// Deprecated: stop a command using the transport's command-scoped signal.
func NewSignal(runspaceID, pipelineID uuid.UUID) *Message {
	return &Message{
		Destination: DestinationServer,
		Type:        MessageTypeSignal,
		RunspaceID:  runspaceID,
		PipelineID:  pipelineID,
		Data:        nil,
	}
}
