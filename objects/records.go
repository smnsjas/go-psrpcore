package objects

// ErrorRecord represents a PowerShell ErrorRecord.
type ErrorRecord struct {
	Exception             ExceptionInfo
	TargetObject          any
	FullyQualifiedErrorID string
	InvocationInfo        *InvocationInfo
	CategoryInfo          CategoryInfo
	ErrorDetails          *ErrorDetails
	PipelineIterationInfo []int
	ScriptStackTrace      string
}

// ExceptionInfo contains exception details.
type ExceptionInfo struct {
	Type           string
	Message        string
	StackTrace     string
	InnerException *ExceptionInfo
}

// InvocationInfo contains command invocation details.
type InvocationInfo struct {
	MyCommand             string
	BoundParameters       map[string]any
	UnboundArguments      []any
	ScriptLineNumber      int
	OffsetInLine          int
	HistoryID             int64
	ScriptName            string
	Line                  string
	PositionMessage       string
	PSScriptRoot          string
	PSCommandPath         string
	InvocationName        string
	CommandOrigin         int32 // Runspace (0) or Internal (1).
	ExpectingInput        bool
	PipelineLength        int32
	PipelinePosition      int32
	PipelineIterationInfo []int
}

// CategoryInfo contains error category information.
type CategoryInfo struct {
	Category   ErrorCategory
	Activity   string
	Reason     string
	TargetName string
	TargetType string
}

// ErrorCategory represents PowerShell error categories.
type ErrorCategory int

// ErrorCategory constants represent PowerShell error categories.
const (
	ErrorCategoryNotSpecified ErrorCategory = iota
	ErrorCategoryOpenError
	ErrorCategoryCloseError
	ErrorCategoryDeviceError
	ErrorCategoryDeadlockDetected
	ErrorCategoryInvalidArgument
	ErrorCategoryInvalidData
	ErrorCategoryInvalidOperation
	ErrorCategoryInvalidResult
	ErrorCategoryInvalidType
	ErrorCategoryMetadataError
	ErrorCategoryNotImplemented
	ErrorCategoryNotInstalled
	ErrorCategoryObjectNotFound
	ErrorCategoryOperationStopped
	ErrorCategoryOperationTimeout
	ErrorCategorySyntaxError
	ErrorCategoryParserError
	ErrorCategoryPermissionDenied
	ErrorCategoryResourceBusy
	ErrorCategoryResourceExists
	ErrorCategoryResourceUnavailable
	ErrorCategoryReadError
	ErrorCategoryWriteError
	ErrorCategoryFromStdErr
	ErrorCategorySecurityError
	ErrorCategoryProtocolError
	ErrorCategoryConnectionError
	ErrorCategoryAuthenticationError
	ErrorCategoryLimitsExceeded
	ErrorCategoryQuotaExceeded
	ErrorCategoryNotEnabled
)

// ErrorDetails contains additional error details.
type ErrorDetails struct {
	Message           string
	RecommendedAction string
}

// ProgressRecord represents a PowerShell progress update.
type ProgressRecord struct {
	ActivityID        int
	ParentActivityID  int
	Activity          string
	StatusDescription string
	CurrentOperation  string
	PercentComplete   int
	SecondsRemaining  int
	RecordType        ProgressRecordType
}

// ProgressRecordType indicates the type of progress record.
type ProgressRecordType int

// ProgressRecordType constants indicate the type of progress record.
const (
	ProgressRecordTypeProcessing ProgressRecordType = iota
	ProgressRecordTypeCompleted
)

// InformationRecord represents a PowerShell information record.
// TimeGenerated is required and ManagedThreadID must fit in a UInt32.
type InformationRecord struct {
	MessageData     any
	Source          string
	TimeGenerated   string // CLIXML DateTime, for example 2026-01-02T03:04:05Z.
	Tags            []string
	User            string
	Computer        string
	ProcessID       uint32
	NativeThreadID  uint32
	ManagedThreadID int
}

// DebugRecord represents a PowerShell debug message.
type DebugRecord struct {
	Message        string
	InvocationInfo *InvocationInfo
}

// WarningRecord represents a PowerShell warning message.
type WarningRecord struct {
	Message        string
	InvocationInfo *InvocationInfo
}

// VerboseRecord represents a PowerShell verbose message.
type VerboseRecord struct {
	Message        string
	InvocationInfo *InvocationInfo
}
