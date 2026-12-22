package host

import (
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

const (
	mockInput      = "test input"
	mockHostName   = "MockHost"
	mockInstanceID = "mock-id"
	mockErrorLine  = "error message"
)

const (
	promptCaption = "caption"
	promptMessage = "message"
	promptTarget  = "target"
	promptUser    = "username"
	choiceYes     = "Yes"
	choiceNo      = "No"
	choiceAccept  = "Accept"
	promptField   = "Field1"
	fieldNameKey  = "Name"
	fieldLabelKey = "Label"
	fieldHelpKey  = "HelpMessage"
	mandatoryKey  = "IsMandatory"
	captionKey    = "Caption"
	messageKey    = "Message"
)

// mockHost implements Host for testing
type mockHost struct {
	ui *mockHostUI
}

func newMockHost() *mockHost {
	return &mockHost{
		ui: &mockHostUI{
			readLineResult: mockInput,
			promptResult:   make(map[string]interface{}),
			choiceResult:   0,
		},
	}
}

func (h *mockHost) GetName() string             { return mockHostName }
func (h *mockHost) GetVersion() Version         { return Version{Major: 1, Minor: 0} }
func (h *mockHost) GetInstanceID() string       { return mockInstanceID }
func (h *mockHost) GetCurrentCulture() string   { return DefaultCulture }
func (h *mockHost) GetCurrentUICulture() string { return DefaultCulture }
func (h *mockHost) UI() HostUI                  { return h.ui }

// mockHostUI implements HostUI for testing
type mockHostUI struct {
	readLineResult      string
	readLineError       error
	writeCallCount      int
	writeErrorCallCount int
	lastWritten         string
	lastError           string
	promptResult        map[string]interface{}
	promptError         error
	credentialResult    *objects.PSCredential
	credentialError     error
	choiceResult        int
	choiceError         error
	// Progress tracking
	lastProgressSourceID int64
	lastProgressRecord   *objects.ProgressRecord
}

func (ui *mockHostUI) ReadLine() (string, error) {
	return ui.readLineResult, ui.readLineError
}

func (ui *mockHostUI) ReadLineAsSecureString() (*objects.SecureString, error) {
	return objects.NewSecureString(ui.readLineResult)
}

func (ui *mockHostUI) Write(text string) {
	ui.writeCallCount++
	ui.lastWritten = text
}

func (ui *mockHostUI) WriteLine(text string) {
	ui.writeCallCount++
	ui.lastWritten = text
}

func (ui *mockHostUI) WriteErrorLine(text string) {
	ui.writeErrorCallCount++
	ui.lastError = text
}

func (ui *mockHostUI) WriteDebugLine(text string) {
	ui.writeCallCount++
	ui.lastWritten = text
}

func (ui *mockHostUI) WriteVerboseLine(text string) {
	ui.writeCallCount++
	ui.lastWritten = text
}

func (ui *mockHostUI) WriteWarningLine(text string) {
	ui.writeCallCount++
	ui.lastWritten = text
}

func (ui *mockHostUI) WriteProgress(sourceID int64, record *objects.ProgressRecord) {
	ui.lastProgressSourceID = sourceID
	ui.lastProgressRecord = record
}

func (ui *mockHostUI) Prompt(_, _ string, _ []FieldDescription) (map[string]interface{}, error) {
	return ui.promptResult, ui.promptError
}

func (ui *mockHostUI) PromptForCredential(
	_, _, _, _ string, _ CredentialTypes, _ CredentialUIOptions,
) (*objects.PSCredential, error) {
	return ui.credentialResult, ui.credentialError
}

func (ui *mockHostUI) PromptForChoice(_, _ string, _ []ChoiceDescription, _ int) (int, error) {
	return ui.choiceResult, ui.choiceError
}

func TestMethodIDString(t *testing.T) {
	tests := []struct {
		id       MethodID
		expected string
	}{
		// PSHost methods (1-8)
		{MethodIDGetName, "GetName"},
		{MethodIDGetVersion, "GetVersion"},
		{MethodIDGetInstanceID, "GetInstanceId"},
		{MethodIDGetCurrentCulture, "GetCurrentCulture"},
		{MethodIDGetCurrentUICulture, "GetCurrentUICulture"},
		{MethodIDSetShouldExit, "SetShouldExit"},
		{MethodIDEnterNestedPrompt, "EnterNestedPrompt"},
		{MethodIDExitNestedPrompt, "ExitNestedPrompt"},

		// Application notification (9-10)
		{MethodIDNotifyBeginApplication, "NotifyBeginApplication"},
		{MethodIDNotifyEndApplication, "NotifyEndApplication"},

		// PSHostUserInterface methods (11-26)
		{MethodIDReadLine, "ReadLine"},
		{MethodIDReadLineAsSecureString, "ReadLineAsSecureString"},
		{MethodIDWrite1, "Write1"},
		{MethodIDWrite2, "Write2"},
		{MethodIDWriteLine1, "WriteLine1"},
		{MethodIDWriteLine2, "WriteLine2"},
		{MethodIDWriteLine3, "WriteLine3"},
		{MethodIDWriteErrorLine, "WriteErrorLine"},
		{MethodIDWriteDebugLine, "WriteDebugLine"},
		{MethodIDWriteProgress, "WriteProgress"},
		{MethodIDWriteVerboseLine, "WriteVerboseLine"},
		{MethodIDWriteWarningLine, "WriteWarningLine"},
		{MethodIDPrompt, "Prompt"},
		{MethodIDPromptForCredential1, "PromptForCredential1"},
		{MethodIDPromptForCredential2, "PromptForCredential2"},
		{MethodIDPromptForChoice, "PromptForChoice"},

		// RawUI methods (27-51)
		{MethodIDGetForegroundColor, "GetForegroundColor"},
		{MethodIDSetWindowTitle, "SetWindowTitle"},

		// Runspace methods (52-55)
		{MethodIDPushRunspace, "PushRunspace"},
		{MethodIDGetRunspace, "GetRunspace"},

		// Additional methods (56)
		{MethodIDPromptForChoiceMultipleSelection, "PromptForChoiceMultipleSelection"},

		// Unknown
		{MethodID(999), "Unknown(999)"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			if got := tt.id.String(); got != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, got)
			}
		})
	}
}

func TestCallbackHandler_HandleReadLine(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           1,
		MethodID:         MethodIDReadLine,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.CallID != 1 {
		t.Errorf("expected CallID 1, got %d", response.CallID)
	}
	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != mockInput {
		t.Errorf("expected 'test input', got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleWriteErrorLine(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           2,
		MethodID:         MethodIDWriteErrorLine,
		MethodParameters: []interface{}{mockErrorLine},
	}

	response := handler.HandleCall(call)

	if response.CallID != 2 {
		t.Errorf("expected CallID 2, got %d", response.CallID)
	}
	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeErrorCallCount != 1 {
		t.Errorf("expected 1 WriteErrorLine call, got %d", host.ui.writeErrorCallCount)
	}
	if host.ui.lastError != mockErrorLine {
		t.Errorf("expected 'error message', got %q", host.ui.lastError)
	}
}

func TestCallbackHandler_HandleWrite(t *testing.T) {
	const mockOutput = "output text"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           3,
		MethodID:         MethodIDWrite1,
		MethodParameters: []interface{}{mockOutput},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 Write call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockOutput {
		t.Errorf("expected 'output text', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandlePromptForChoice(t *testing.T) {
	host := newMockHost()
	host.ui.choiceResult = 1
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:   4,
		MethodID: MethodIDPromptForChoice,
		MethodParameters: []interface{}{
			promptCaption,
			promptMessage,
			[]ChoiceDescription{},
			int32(0), // default choice
		},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != 1 {
		t.Errorf("expected choice 1, got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_MissingParameters(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           5,
		MethodID:         MethodIDWriteErrorLine,
		MethodParameters: []interface{}{}, // Missing required parameter
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for missing parameters")
	}
}

func TestCallbackHandler_InvalidParameterType(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           6,
		MethodID:         MethodIDWriteErrorLine,
		MethodParameters: []interface{}{123}, // Wrong type (int instead of string)
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for invalid parameter type")
	}
}

func TestCallbackHandler_UnsupportedMethod(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           7,
		MethodID:         MethodID(999),
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for unsupported method")
	}
}

func TestCallbackHandler_WithNullHost(t *testing.T) {
	handler := NewCallbackHandler(NewNullHost())

	call := &RemoteHostCall{
		CallID:           8,
		MethodID:         MethodIDReadLine,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	// NullHost should not raise exceptions
	if response.ExceptionRaised {
		t.Errorf("expected no exception from NullHost, got: %v", response.ReturnValue)
	}
}

// Test PSHost methods (1-8)
func TestCallbackHandler_HandleGetName(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           10,
		MethodID:         MethodIDGetName,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != mockHostName {
		t.Errorf("expected 'MockHost', got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleGetVersion(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           11,
		MethodID:         MethodIDGetVersion,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	version, ok := response.ReturnValue.(Version)
	if !ok {
		t.Errorf("expected Version type, got %T", response.ReturnValue)
	}
	if version.Major != 1 || version.Minor != 0 {
		t.Errorf("expected version 1.0, got %d.%d", version.Major, version.Minor)
	}
}

func TestCallbackHandler_HandleReadLineAsSecureString(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           12,
		MethodID:         MethodIDReadLineAsSecureString,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue == nil {
		t.Error("expected SecureString, got nil")
	}
}

func TestCallbackHandler_HandleWrite2(t *testing.T) {
	const mockColorOutput = "colored text"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           13,
		MethodID:         MethodIDWrite2,
		MethodParameters: []interface{}{int32(15), int32(0), mockColorOutput},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 Write call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockColorOutput {
		t.Errorf("expected 'colored text', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteLine2(t *testing.T) {
	const mockLine = "line text"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           14,
		MethodID:         MethodIDWriteLine2,
		MethodParameters: []interface{}{mockLine},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteLine call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockLine {
		t.Errorf("expected 'line text', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleGetInstanceID(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           20,
		MethodID:         MethodIDGetInstanceID,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != mockInstanceID {
		t.Errorf("expected 'mock-id', got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleGetCurrentCulture(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           21,
		MethodID:         MethodIDGetCurrentCulture,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != DefaultCulture {
		t.Errorf("expected 'en-US', got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleGetCurrentUICulture(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           22,
		MethodID:         MethodIDGetCurrentUICulture,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if response.ReturnValue != DefaultCulture {
		t.Errorf("expected 'en-US', got %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleSetShouldExit(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           23,
		MethodID:         MethodIDSetShouldExit,
		MethodParameters: []interface{}{int32(1)}, // exit code
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	// Verify behavior if host interface supports it (MockHost is partial)
}

func TestCallbackHandler_HandleEnterNestedPrompt(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           24,
		MethodID:         MethodIDEnterNestedPrompt,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	// EnterNestedPrompt returns "not supported" error
	if !response.ExceptionRaised {
		t.Error("expected exception (not supported), got no exception")
	}
}

func TestCallbackHandler_HandleExitNestedPrompt(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           25,
		MethodID:         MethodIDExitNestedPrompt,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	// ExitNestedPrompt returns "not supported" error
	if !response.ExceptionRaised {
		t.Error("expected exception (not supported), got no exception")
	}
}

func TestCallbackHandler_HandleNotifyBeginApplication(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           26,
		MethodID:         MethodIDNotifyBeginApplication,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleNotifyEndApplication(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           27,
		MethodID:         MethodIDNotifyEndApplication,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandleWriteLine1(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           28,
		MethodID:         MethodIDWriteLine1,
		MethodParameters: []interface{}{}, // Empty line
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteLine call, got %d", host.ui.writeCallCount)
	}
	// mockHostUI.WriteLine sets lastWritten even for empty string
	if host.ui.lastWritten != "" {
		t.Errorf("expected empty string, got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteDebugLine(t *testing.T) {
	const mockDebug = "debug msg"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           29,
		MethodID:         MethodIDWriteDebugLine,
		MethodParameters: []interface{}{mockDebug},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteDebugLine call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockDebug {
		t.Errorf("expected 'debug msg', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteVerboseLine(t *testing.T) {
	const mockVerbose = "verbose msg"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           30,
		MethodID:         MethodIDWriteVerboseLine,
		MethodParameters: []interface{}{mockVerbose},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteVerboseLine call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockVerbose {
		t.Errorf("expected 'verbose msg', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteWarningLine(t *testing.T) {
	const mockWarning = "warning msg"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           31,
		MethodID:         MethodIDWriteWarningLine,
		MethodParameters: []interface{}{mockWarning},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteWarningLine call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockWarning {
		t.Errorf("expected 'warning msg', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteProgress(t *testing.T) {
	const itemOperation = "Item 5 of 10"
	const processingStatus = "Processing items"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	// Create realistic PSObject parameter with all fields
	progressObj := &serialization.PSObject{
		TypeNames: []string{progressTypeName},
		Properties: map[string]interface{}{
			progressActivityIDKey:       int32(5),
			progressParentActivityIDKey: int32(2),
			progressActivityKey:         testActivity,
			progressStatusKey:           processingStatus,
			progressCurrentOperationKey: itemOperation,
			progressPercentCompleteKey:  int32(50),
			progressSecondsRemainingKey: int32(30),
			progressRecordTypeKey:       int32(0), // Processing
		},
	}

	call := &RemoteHostCall{
		CallID:           15,
		MethodID:         MethodIDWriteProgress,
		MethodParameters: []interface{}{int64(123), progressObj},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}

	// Verify sourceID was captured
	if host.ui.lastProgressSourceID != 123 {
		t.Errorf("expected sourceID=123, got %d", host.ui.lastProgressSourceID)
	}

	// Verify ProgressRecord was deserialized and passed (not nil)
	if host.ui.lastProgressRecord == nil {
		t.Fatal("expected non-nil ProgressRecord to be passed to UI")
	}

	record := host.ui.lastProgressRecord

	// Verify all fields were correctly deserialized
	if record.ActivityID != 5 {
		t.Errorf("expected ActivityId=5, got %d", record.ActivityID)
	}
	if record.ParentActivityID != 2 {
		t.Errorf("expected ParentActivityId=2, got %d", record.ParentActivityID)
	}
	if record.Activity != testActivity {
		t.Errorf("expected Activity='Test Progress', got %q", record.Activity)
	}
	if record.StatusDescription != processingStatus {
		t.Errorf("expected StatusDescription='Processing items', got %q", record.StatusDescription)
	}
	if record.CurrentOperation != itemOperation {
		t.Errorf("expected CurrentOperation='Item 5 of 10', got %q", record.CurrentOperation)
	}
	if record.PercentComplete != 50 {
		t.Errorf("expected PercentComplete=50, got %d", record.PercentComplete)
	}
	if record.SecondsRemaining != 30 {
		t.Errorf("expected SecondsRemaining=30, got %d", record.SecondsRemaining)
	}
	if record.RecordType != objects.ProgressRecordTypeProcessing {
		t.Errorf("expected RecordType=Processing, got %d", record.RecordType)
	}
}

func TestCallbackHandler_HandleWriteProgress_InvalidRecord(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	// Pass invalid type for ProgressRecord parameter
	call := &RemoteHostCall{
		CallID:           16,
		MethodID:         MethodIDWriteProgress,
		MethodParameters: []interface{}{int64(456), "invalid"},
	}

	response := handler.HandleCall(call)

	// Should not raise exception (graceful degradation)
	if response.ExceptionRaised {
		t.Errorf("expected no exception for invalid progress record, got: %v", response.ReturnValue)
	}

	// Should pass nil when conversion fails
	if host.ui.lastProgressRecord != nil {
		t.Errorf("expected nil ProgressRecord on conversion error, got %+v", host.ui.lastProgressRecord)
	}
}

func TestCallbackHandler_HandlePromptForCredential2(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:   16,
		MethodID: MethodIDPromptForCredential2,
		MethodParameters: []interface{}{
			promptCaption,
			promptMessage,
			promptUser,
			promptTarget,
			int32(3), // CredentialTypeDefault
			int32(0), // CredentialUIOptionNone
		},
	}

	response := handler.HandleCall(call)

	// NullHost returns nil for credentials, which is acceptable
	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_RawUIMethodsNotImplemented(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           17,
		MethodID:         MethodIDGetForegroundColor,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for RawUI method")
	}
}

func TestCallbackHandler_RunspaceMethodsNotImplemented(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           18,
		MethodID:         MethodIDPushRunspace,
		MethodParameters: []interface{}{},
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for Runspace method")
	}
}

// Test that method ID values are correct per MS-PSRP spec
func TestMethodIDValues(t *testing.T) {
	tests := []struct {
		id       MethodID
		expected int32
	}{
		{MethodIDGetName, 1},
		{MethodIDGetVersion, 2},
		{MethodIDGetInstanceID, 3},
		{MethodIDGetCurrentCulture, 4},
		{MethodIDGetCurrentUICulture, 5},
		{MethodIDReadLine, 11},
		{MethodIDReadLineAsSecureString, 12},
		{MethodIDWrite1, 13},
		{MethodIDWriteErrorLine, 18},
		{MethodIDWriteDebugLine, 19},
		{MethodIDWriteProgress, 20},
		{MethodIDWriteVerboseLine, 21},
		{MethodIDWriteWarningLine, 22},
		{MethodIDPrompt, 23},
		{MethodIDPromptForCredential1, 24},
		{MethodIDPromptForCredential2, 25},
		{MethodIDPromptForChoice, 26},
		{MethodIDGetForegroundColor, 27},
		{MethodIDGetWindowTitle, 41},
		{MethodIDSetWindowTitle, 42},
		{MethodIDGetMaxWindowSize, 43},
		{MethodIDGetMaxPhysicalWindowSize, 44},
		{MethodIDGetKeyAvailable, 45},
		{MethodIDReadKey, 46},
		{MethodIDFlushInputBuffer, 47},
		{MethodIDSetBufferContents1, 48},
		{MethodIDSetBufferContents2, 49},
		{MethodIDGetBufferContents, 50},
		{MethodIDScrollBufferContents, 51},
		{MethodIDPushRunspace, 52},
		{MethodIDPopRunspace, 53},
		{MethodIDGetIsRunspacePushed, 54},
		{MethodIDGetRunspace, 55},
		{MethodIDPromptForChoiceMultipleSelection, 56},
	}

	for _, tt := range tests {
		t.Run(tt.id.String(), func(t *testing.T) {
			if int32(tt.id) != tt.expected {
				t.Errorf("expected method ID %d to have value %d, got %d", tt.id, tt.expected, int32(tt.id))
			}
		})
	}
}

// Phase 2: Medium Complexity tests

func TestCallbackHandler_HandleWriteLine3(t *testing.T) {
	const mockColorLine = "colored line text"
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:   32,
		MethodID: MethodIDWriteLine3,
		MethodParameters: []interface{}{
			int32(15), // foreground color
			int32(0),  // background color
			mockColorLine,
		},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	if host.ui.writeCallCount != 1 {
		t.Errorf("expected 1 WriteLine call, got %d", host.ui.writeCallCount)
	}
	if host.ui.lastWritten != mockColorLine {
		t.Errorf("expected 'colored line text', got %q", host.ui.lastWritten)
	}
}

func TestCallbackHandler_HandleWriteLine3_MissingParams(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           33,
		MethodID:         MethodIDWriteLine3,
		MethodParameters: []interface{}{int32(15)}, // Missing 2 params
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for missing parameters")
	}
}

func TestCallbackHandler_HandlePromptForCredential1(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:   34,
		MethodID: MethodIDPromptForCredential1,
		MethodParameters: []interface{}{
			promptCaption,
			promptMessage,
			promptUser,
			promptTarget,
		},
	}

	response := handler.HandleCall(call)

	// mockHostUI returns nil for credentials, which is acceptable
	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandlePromptForCredential1_MissingParams(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           35,
		MethodID:         MethodIDPromptForCredential1,
		MethodParameters: []interface{}{promptCaption, promptMessage}, // Missing userName, targetName
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for missing parameters")
	}
}

// Phase 3: Complex Handlers tests

func TestCallbackHandler_HandlePrompt(t *testing.T) {
	const promptValue = "test value"
	host := newMockHost()
	host.ui.promptResult = map[string]interface{}{fieldNameKey: promptValue}
	handler := NewCallbackHandler(host)

	// Test with native Go []FieldDescription
	call := &RemoteHostCall{
		CallID:   36,
		MethodID: MethodIDPrompt,
		MethodParameters: []interface{}{
			"Enter Details",
			"Please fill in the following:",
			[]FieldDescription{
				{Name: fieldNameKey, Label: "Your Name", IsMandatory: true},
			},
		},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
	result, ok := response.ReturnValue.(map[string]interface{})
	if !ok {
		t.Errorf("expected map[string]interface{}, got %T", response.ReturnValue)
	}
	if result[fieldNameKey] != promptValue {
		t.Errorf("expected 'test value', got %v", result[fieldNameKey])
	}
}

func TestCallbackHandler_HandlePrompt_WithPSObjects(t *testing.T) {
	host := newMockHost()
	host.ui.promptResult = map[string]interface{}{promptField: "value1"}
	handler := NewCallbackHandler(host)

	// Test with PSObject field descriptions (like real server sends)
	fieldObj := &serialization.PSObject{
		TypeNames: []string{"System.Management.Automation.Host.FieldDescription"},
		Properties: map[string]interface{}{
			fieldNameKey:            promptField,
			fieldLabelKey:           "Field 1 Label",
			"ParameterTypeName":     "String",
			"ParameterTypeFullName": "System.String",
			fieldHelpKey:            "Enter Field 1",
			mandatoryKey:            true,
		},
	}

	call := &RemoteHostCall{
		CallID:   37,
		MethodID: MethodIDPrompt,
		MethodParameters: []interface{}{
			captionKey,
			messageKey,
			[]interface{}{fieldObj}, // List of PSObjects
		},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandlePrompt_EmptyFieldList(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:   38,
		MethodID: MethodIDPrompt,
		MethodParameters: []interface{}{
			captionKey,
			messageKey,
			[]interface{}{}, // Empty list
		},
	}

	response := handler.HandleCall(call)

	if response.ExceptionRaised {
		t.Errorf("expected no exception for empty field list, got: %v", response.ReturnValue)
	}
}

func TestCallbackHandler_HandlePrompt_MissingParams(t *testing.T) {
	host := newMockHost()
	handler := NewCallbackHandler(host)

	call := &RemoteHostCall{
		CallID:           39,
		MethodID:         MethodIDPrompt,
		MethodParameters: []interface{}{promptCaption, promptMessage}, // Missing descriptions
	}

	response := handler.HandleCall(call)

	if !response.ExceptionRaised {
		t.Error("expected exception for missing parameters")
	}
}

func TestConvertToFieldDescription_PSObject(t *testing.T) {
	const promptHelp = "Help text"
	const promptLabel = "Test Label"
	const fullFieldName = "TestField"
	obj := &serialization.PSObject{
		Properties: map[string]interface{}{
			fieldNameKey:  fullFieldName,
			fieldLabelKey: promptLabel,
			fieldHelpKey:  promptHelp,
			mandatoryKey:  true,
		},
	}

	fd, err := convertToFieldDescription(obj)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fd.Name != fullFieldName {
		t.Errorf("expected Name='TestField', got %q", fd.Name)
	}
	if fd.Label != promptLabel {
		t.Errorf("expected Label='Test Label', got %q", fd.Label)
	}
	if fd.HelpMessage != promptHelp {
		t.Errorf("expected HelpMessage='Help text', got %q", fd.HelpMessage)
	}
	if !fd.IsMandatory {
		t.Error("expected IsMandatory=true")
	}
}

func TestConvertToFieldDescription_MissingOptionalFields(t *testing.T) {
	const minimalFieldName = "MinimalField"
	// Test with minimal fields (only Name)
	obj := &serialization.PSObject{
		Properties: map[string]interface{}{
			fieldNameKey: minimalFieldName,
		},
	}

	fd, err := convertToFieldDescription(obj)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fd.Name != minimalFieldName {
		t.Errorf("expected Name='MinimalField', got %q", fd.Name)
	}
	// Optional fields should be zero values
	if fd.HelpMessage != "" {
		t.Errorf("expected empty HelpMessage, got %q", fd.HelpMessage)
	}
	if fd.IsMandatory {
		t.Error("expected IsMandatory=false by default")
	}
}

func TestConvertToFieldDescription_InvalidType(t *testing.T) {
	_, err := convertToFieldDescription("invalid string type")
	if err == nil {
		t.Error("expected error for invalid type")
	}
}

func TestConvertToFieldDescriptions_NativeSlice(t *testing.T) {
	input := []FieldDescription{
		{Name: promptField},
		{Name: "Field2"},
	}

	result, err := convertToFieldDescriptions(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 fields, got %d", len(result))
	}
}

func TestConvertToFieldDescriptions_InvalidType(t *testing.T) {
	_, err := convertToFieldDescriptions("invalid type")
	if err == nil {
		t.Error("expected error for invalid type")
	}
}

func TestConvertToChoiceDescription_PSObject(t *testing.T) {
	obj := &serialization.PSObject{
		Properties: map[string]interface{}{
			fieldLabelKey: choiceYes,
			fieldHelpKey:  choiceAccept,
		},
	}

	cd, err := convertToChoiceDescription(obj)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cd.Label != choiceYes {
		t.Errorf("expected Label='Yes', got %q", cd.Label)
	}
	if cd.HelpMessage != choiceAccept {
		t.Errorf("expected HelpMessage='Accept', got %q", cd.HelpMessage)
	}
}

func TestConvertToChoiceDescription_MissingOptional(t *testing.T) {
	obj := &serialization.PSObject{
		Properties: map[string]interface{}{
			fieldLabelKey: choiceNo,
		},
	}

	cd, err := convertToChoiceDescription(obj)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cd.Label != choiceNo {
		t.Errorf("expected Label='No', got %q", cd.Label)
	}
	if cd.HelpMessage != "" {
		t.Errorf("expected empty HelpMessage, got %q", cd.HelpMessage)
	}
}

func TestUnsupportedMultipleSelectionReturnsException(t *testing.T) {
	call := &RemoteHostCall{
		CallID: 40, MethodID: MethodIDPromptForChoiceMultipleSelection,
		MethodParameters: []any{captionKey, messageKey, []ChoiceDescription{{Label: "A"}, {Label: "B"}}, []int32{0}},
	}
	response := NewCallbackHandler(newMockHost()).HandleCall(call)
	if !response.ExceptionRaised || response.MethodID != call.MethodID || response.CallID != call.CallID {
		t.Error("unsupported multiple choice was reported as an accepted selection")
	}
}
