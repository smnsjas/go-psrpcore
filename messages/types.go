package messages

// MessageType identifies a PSRP message (MS-PSRP 2.2.1).
type MessageType uint32

// The constants follow the payload definitions in MS-PSRP 2.2.2.
const (
	MessageTypeSessionCapability     MessageType = 0x00010002 // 2.2.2.1 SESSION_CAPABILITY
	MessageTypeInitRunspacePool      MessageType = 0x00010004 // 2.2.2.2 INIT_RUNSPACEPOOL
	MessageTypePublicKey             MessageType = 0x00010005 // 2.2.2.3 PUBLIC_KEY
	MessageTypeEncryptedSessionKey   MessageType = 0x00010006 // 2.2.2.4 ENCRYPTED_SESSION_KEY
	MessageTypePublicKeyRequest      MessageType = 0x00010007 // 2.2.2.5 PUBLIC_KEY_REQUEST
	MessageTypeSetMaxRunspaces       MessageType = 0x00021002 // 2.2.2.6 SET_MAX_RUNSPACES
	MessageTypeSetMinRunspaces       MessageType = 0x00021003 // 2.2.2.7 SET_MIN_RUNSPACES
	MessageTypeRunspaceAvailability  MessageType = 0x00021004 // 2.2.2.8 RUNSPACE_AVAILABILITY
	MessageTypeRunspacePoolState     MessageType = 0x00021005 // 2.2.2.9 RUNSPACEPOOL_STATE
	MessageTypeCreatePipeline        MessageType = 0x00021006 // 2.2.2.10 CREATE_PIPELINE
	MessageTypeGetAvailableRunspaces MessageType = 0x00021007 // 2.2.2.11 GET_AVAILABLE_RUNSPACES
	MessageTypeUserEvent             MessageType = 0x00021008 // 2.2.2.12 USER_EVENT
	MessageTypeApplicationPrivate    MessageType = 0x00021009 // 2.2.2.13 APPLICATION_PRIVATE_DATA
	MessageTypeGetCommandMetadata    MessageType = 0x0002100A // 2.2.2.14 GET_COMMAND_METADATA
	MessageTypeRunspaceHostCall      MessageType = 0x00021100 // 2.2.2.15 RUNSPACEPOOL_HOST_CALL
	MessageTypeRunspaceHostResponse  MessageType = 0x00021101 // 2.2.2.16 RUNSPACEPOOL_HOST_RESPONSE
	MessageTypePipelineInput         MessageType = 0x00041002 // 2.2.2.17 PIPELINE_INPUT
	MessageTypeEndOfPipelineInput    MessageType = 0x00041003 // 2.2.2.18 END_OF_PIPELINE_INPUT
	MessageTypePipelineOutput        MessageType = 0x00041004 // 2.2.2.19 PIPELINE_OUTPUT
	MessageTypeErrorRecord           MessageType = 0x00041005 // 2.2.2.20 ERROR_RECORD
	MessageTypePipelineState         MessageType = 0x00041006 // 2.2.2.21 PIPELINE_STATE
	MessageTypeDebugRecord           MessageType = 0x00041007 // 2.2.2.22 DEBUG_RECORD
	MessageTypeVerboseRecord         MessageType = 0x00041008 // 2.2.2.23 VERBOSE_RECORD
	MessageTypeWarningRecord         MessageType = 0x00041009 // 2.2.2.24 WARNING_RECORD
	MessageTypeProgressRecord        MessageType = 0x00041010 // 2.2.2.25 PROGRESS_RECORD
	MessageTypeInformationRecord     MessageType = 0x00041011 // 2.2.2.26 INFORMATION_RECORD
	MessageTypePipelineHostCall      MessageType = 0x00041100 // 2.2.2.27 PIPELINE_HOST_CALL
	MessageTypePipelineHostResponse  MessageType = 0x00041101 // 2.2.2.28 PIPELINE_HOST_RESPONSE
	MessageTypeConnectRunspacePool   MessageType = 0x00010008 // 2.2.2.29 CONNECT_RUNSPACEPOOL
	MessageTypeRunspacePoolInitData  MessageType = 0x0002100B // 2.2.2.30 RUNSPACEPOOL_INIT_DATA
	MessageTypeResetRunspaceState    MessageType = 0x0002100C // 2.2.2.31 RESET_RUNSPACE_STATE
)

// Legacy values outside the MS-PSRP message type table.
const (
	// MessageTypeSignal is a legacy, unassigned message type.
	//
	// Deprecated: Stop a command using the transport's command-scoped signal.
	MessageTypeSignal MessageType = 0x00041001
	// MessageTypeDisconnectRunspacePool is an unassigned extension value.
	MessageTypeDisconnectRunspacePool MessageType = 0x0001000C
)

// RunspacePoolState is the wire value of RunspaceState (MS-PSRP 2.2.3.4).
// Use protocol values here. The PowerShell SDK uses a different local enum.
type RunspacePoolState int32

// Values of the RunspaceState property in RUNSPACEPOOL_STATE messages.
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

// PipelineState is the PSInvocationState wire value (MS-PSRP 2.2.3.5).
type PipelineState int32

// Values of the PipelineState property in PIPELINE_STATE messages.
const (
	PipelineStateNotStarted   PipelineState = 0
	PipelineStateRunning      PipelineState = 1
	PipelineStateStopping     PipelineState = 2
	PipelineStateStopped      PipelineState = 3
	PipelineStateCompleted    PipelineState = 4
	PipelineStateFailed       PipelineState = 5
	PipelineStateDisconnected PipelineState = 6
)
