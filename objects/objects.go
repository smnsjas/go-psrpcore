// Package objects defines PowerShell complex object types.
//
// This package provides Go representations of common PowerShell objects
// that require special handling during serialization, such as PSCredential,
// SecureString, ErrorRecord, and various information records.
//
// # PSCredential
//
// PSCredential wraps a username and SecureString password:
//
//	cred := objects.NewPSCredential("user", securePassword)
//
// # SecureString
//
// SecureString provides encrypted string storage for sensitive data:
//
//	ss, err := objects.NewSecureString("secret")
//	if err != nil {
//		return err
//	}
//	defer ss.Clear() // Clear from memory when done
//
// # ErrorRecord
//
// ErrorRecord represents PowerShell errors with full context:
//
//	err := objects.ErrorRecord{
//	    Exception: "System.Exception",
//	    Message:   "Something went wrong",
//	    // ...
//	}
//
// # Reference
//
// MS-PSRP Section 2.2.5.2: https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package objects

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sync"
)

// PSCredential represents a PowerShell PSCredential object.
type PSCredential struct {
	UserName string
	Password *SecureString
}

// NewPSCredential creates a new PSCredential.
func NewPSCredential(userName string, password *SecureString) *PSCredential {
	return &PSCredential{
		UserName: userName,
		Password: password,
	}
}

// Clear securely clears the credential from memory.
func (c *PSCredential) Clear() {
	if c.Password != nil {
		c.Password.Clear()
	}
}

// SecureString represents an encrypted string for sensitive data.
// The local representation is process-specific and must never be sent as CLIXML.
type SecureString struct {
	mu        sync.RWMutex
	encrypted []byte
	key       []byte
}

// Format prevents formatting verbs (including %#v) from disclosing the local key.
func (*SecureString) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "[SecureString]") }

// NewSecureString creates a SecureString from plaintext.
// Returns an error if cryptographic operations fail.
func NewSecureString(plaintext string) (*SecureString, error) {
	ss := &SecureString{}
	ss.key = make([]byte, 32)

	// Generate random encryption key
	if _, err := io.ReadFull(rand.Reader, ss.key); err != nil {
		return nil, fmt.Errorf("failed to generate encryption key: %w", err)
	}

	// Encrypt the plaintext
	block, err := aes.NewCipher(ss.key)
	if err != nil {
		return nil, fmt.Errorf("failed to create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	ss.encrypted = gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return ss, nil
}

// Decrypt returns the plaintext value.
// The caller should clear the returned slice when done.
func (s *SecureString) Decrypt() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.key) == 0 || len(s.encrypted) == 0 {
		return nil, errors.New("secure string is unavailable")
	}

	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(s.encrypted) < nonceSize {
		return nil, io.ErrUnexpectedEOF
	}

	nonce, ciphertext := s.encrypted[:nonceSize], s.encrypted[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// NewSecureStringFromEncrypted creates a SecureString from already encrypted bytes.
// It retains opaque data for EncryptedBytes only. It cannot recover a local key.
//
// Deprecated: Use NewSecureString or a session-aware CLIXML deserializer.
func NewSecureStringFromEncrypted(encrypted []byte) *SecureString {
	// Copy buffer to avoid retaining reference
	buf := make([]byte, len(encrypted))
	copy(buf, encrypted)
	return &SecureString{
		encrypted: buf,
	}
}

// EncryptedBytes returns the raw encrypted bytes.
// This is not the wire representation.
func (s *SecureString) EncryptedBytes() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	buf := make([]byte, len(s.encrypted))
	copy(buf, s.encrypted)
	return buf
}

// Clear securely clears the SecureString from memory.
func (s *SecureString) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.encrypted)
	clear(s.key)
	s.key = nil
	s.encrypted = nil
}

// ErrorRecord represents a PowerShell ErrorRecord.
type ErrorRecord struct {
	Exception             ExceptionInfo
	TargetObject          interface{}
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
	MyCommand        string
	BoundParameters  map[string]interface{}
	UnboundArguments []interface{}
	ScriptLineNumber int
	OffsetInLine     int
	HistoryID        int64
	ScriptName       string
	Line             string
	PositionMessage  string
	PSScriptRoot     string
	PSCommandPath    string
	InvocationName   string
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
type InformationRecord struct {
	MessageData     interface{}
	Source          string
	TimeGenerated   string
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

// VerboseRecord represents a PowerShell verbose message.
type VerboseRecord struct {
	Message        string
	InvocationInfo *InvocationInfo
}

// ScriptBlock represents a PowerShell ScriptBlock.
// Serialization: <SB>text</SB>
type ScriptBlock struct {
	Text string
}

// String returns the script block text.
func (s ScriptBlock) String() string {
	return s.Text
}

// CommandParameter represents a parameter for a PowerShell command.
type CommandParameter struct {
	Name  string
	Value interface{}
}

// Command represents a single PowerShell command (cmdlet or script).
type Command struct {
	Name             string
	IsScript         bool
	UseLocalScope    bool
	UseLocalScopeSet bool   // Set to request an explicit false instead of the default scope.
	MergeMyResult    string // "None", "Error", or "All"; selected streams merge into output.
	Parameters       []CommandParameter
}

// PowerShell represents a pipeline of commands to be executed.
// This structure corresponds to the serialized object graph sent in CREATE_PIPELINE.
type PowerShell struct {
	Commands []Command
	IsNested bool `xml:"IsNested"`
	// NoInput: If true, the client MUST NOT send any input (MS-PSRP 2.2.2.10)
	NoInput                          bool      `xml:"NoInput"`
	ApartmentState                   int       `xml:"ApartmentState"`      // STA=0, MTA=1, Unknown=2.
	RemoteStreamOptions              int       `xml:"RemoteStreamOptions"` // Bit mask; 0 disables all invocation info.
	AddToHistory                     bool      `xml:"AddToHistory"`
	History                          *string   `xml:"History"` // Optional history text; nil uses PowerShell's default.
	HostInfo                         *HostInfo `xml:"HostInfo"`
	RedirectShellErrorOutputToOutput bool      `xml:"RedirectShellErrorOutputToOutput"`
}

// NewPowerShell creates a new PowerShell pipeline object.
func NewPowerShell() *PowerShell {
	return &PowerShell{
		Commands:            make([]Command, 0),
		ApartmentState:      2,     // Unknown
		RemoteStreamOptions: 15,    // Include invocation info in all supported streams.
		AddToHistory:        false, // Default
		HostInfo: &HostInfo{
			HostDefaultData: &HostDefaultData{Data: make(map[string]interface{})},
			IsHostNull:      true,
			IsHostUINull:    true,
			IsHostRawUINull: true,
			UseRunspaceHost: true,
		},
	}
}

// AddCommand adds a command to the pipeline.
func (p *PowerShell) AddCommand(name string, isScript bool) {
	p.Commands = append(p.Commands, Command{
		Name:          name,
		IsScript:      isScript,
		MergeMyResult: "None",
		Parameters:    make([]CommandParameter, 0),
	})
}

// AddParameter adds a parameter to the last command in the pipeline.
func (p *PowerShell) AddParameter(name string, value interface{}) {
	if len(p.Commands) == 0 {
		return
	}
	idx := len(p.Commands) - 1
	p.Commands[idx].Parameters = append(p.Commands[idx].Parameters, CommandParameter{
		Name:  name,
		Value: value,
	})
}

// ParameterMetadata represents metadata for a command parameter.
type ParameterMetadata struct {
	Name string
	Type string // e.g., "System.String"
}

// CommandMetadata represents metadata for a discovered command.
type CommandMetadata struct {
	Name        string
	CommandType int // 1=Alias, 2=Function, 4=Filter, 8=Cmdlet
	Parameters  map[string]ParameterMetadata
}

// Version represents a numeric version (Major.Minor.Build.Revision).
// Serialization: <Version>1.2.3.4</Version>
type Version struct {
	Major    int
	Minor    int
	Build    int
	Revision int
}

// String returns the string representation of the version (e.g., "1.0.0.0").
func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d.%d", v.Major, v.Minor, v.Build, v.Revision)
}
