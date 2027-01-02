package serialization

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/smnsjas/go-psrpcore/objects"
)

const extendedFlag = "SerializeExtendedInfo"
const informationTime = "2026-01-02T03:04:05Z"

func roundTripRecord(t *testing.T, record any) *PSObject {
	t.Helper()
	s := NewSerializer()
	defer s.Close()
	data, err := s.Serialize(record)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDeserializer()
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 {
		t.Fatalf("got %d records", len(values))
	}
	obj, ok := values[0].(*PSObject)
	if !ok || len(obj.TypeNames) == 0 {
		t.Fatalf("want typed object, got %T", values[0])
	}
	return obj
}

func TestRecordVersion(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	for _, tc := range []struct {
		value any
		want  string
	}{
		{objects.Version{Major: 1, Minor: 2, Build: -1, Revision: -1}, "<Version>1.2</Version>"},
		{&objects.Version{Major: 1, Minor: 2, Build: 0, Revision: -1}, "<Version>1.2.0</Version>"},
	} {
		got, err := s.SerializeRaw(tc.value)
		if err != nil || string(got) != tc.want {
			t.Fatalf("version = %s, %v", got, err)
		}
	}
	for _, v := range []objects.Version{
		{Major: 1, Minor: 2, Build: -1, Revision: 0},
		{Major: 1, Minor: 2, Build: -2, Revision: -1},
		{Major: 1, Minor: 2, Build: 3, Revision: -2},
	} {
		if _, err := s.SerializeRaw(v); !errors.Is(err, ErrInvalidCLIXML) {
			t.Errorf("invalid version %v: %v", v, err)
		}
	}
}

func TestRecordErrorFields(t *testing.T) {
	t.Parallel()
	record := objects.ErrorRecord{
		Exception: objects.ExceptionInfo{Type: "System.IO.IOException", Message: "disk",
			InnerException: &objects.ExceptionInfo{Message: "cause"}},
		CategoryInfo:     objects.CategoryInfo{Category: objects.ErrorCategoryReadError, TargetName: "report.txt", TargetType: "String"},
		ErrorDetails:     &objects.ErrorDetails{Message: "failed", RecommendedAction: "retry"},
		ScriptStackTrace: "line 2",
	}
	o := roundTripRecord(t, record)
	if len(o.Properties) != 0 || o.String() != record.ErrorDetails.Message {
		t.Fatal("expected extended error properties and details text")
	}
	for name, want := range map[string]any{
		"FullyQualifiedErrorId": "", "TargetObject": nil, "ErrorCategory_Category": int32(22),
		"ErrorCategory_Activity":         "",
		"ErrorCategory_Reason":           "",
		"ErrorCategory_TargetName":       record.CategoryInfo.TargetName,
		"ErrorCategory_TargetType":       record.CategoryInfo.TargetType,
		"ErrorCategory_Message":          record.ErrorDetails.Message,
		extendedFlag:                     false,
		"ErrorDetails_Message":           record.ErrorDetails.Message,
		"ErrorDetails_RecommendedAction": record.ErrorDetails.RecommendedAction,
		"ErrorDetails_ScriptStackTrace":  record.ScriptStackTrace,
	} {
		if got, ok := o.Members[name]; !ok || got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if _, ok := o.Members["PipelineIterationInfo"]; ok {
		t.Error("unexpected pipeline state")
	}
	ex, ok := o.Members["Exception"].(*PSObject)
	if !ok || ex.TypeNames[0] != record.Exception.Type {
		t.Fatal("missing exception type")
	}
	cause, ok := ex.Properties["InnerException"].(*PSObject)
	if !ok || cause.Properties["Message"] != record.Exception.InnerException.Message {
		t.Error("missing inner exception")
	}
}

func TestRecordDiagnostics(t *testing.T) {
	t.Parallel()
	const message = "<&>"
	for _, tc := range []struct {
		kind   string
		record any
	}{
		{"DebugRecord", objects.DebugRecord{Message: message}},
		{"WarningRecord", objects.WarningRecord{Message: message}},
		{"VerboseRecord", objects.VerboseRecord{Message: message}},
	} {
		o := roundTripRecord(t, tc.record)
		if o.TypeNames[0] != "System.Management.Automation."+tc.kind || o.Members["InformationalRecord_Message"] != message ||
			o.Members["InformationalRecord_SerializeInvocationInfo"] != false || len(o.Members) != 2 {
			t.Errorf("unexpected %s: %#v", tc.kind, o)
		}
	}
}

func TestRecordInformation(t *testing.T) {
	t.Parallel()
	r := objects.InformationRecord{MessageData: "payload text", Source: "source", TimeGenerated: "2026-01-02T03:04:05.1234567Z",
		Tags: []string{"tag1", "tag2"}, User: "user", Computer: "pc", ProcessID: 42, NativeThreadID: 1, ManagedThreadID: 7}
	for _, record := range []any{r, &r} {
		o := roundTripRecord(t, record)
		got, ok := o.Properties["TimeGenerated"].(time.Time)
		if !ok || got.Format(time.RFC3339Nano) != r.TimeGenerated || o.Properties["ManagedThreadId"] != uint32(7) ||
			o.Properties["ProcessId"] != uint32(42) || o.Properties["NativeThreadId"] != uint32(1) ||
			o.Properties["MessageData"] != r.MessageData || o.Properties["Source"] != r.Source || o.Properties["User"] != r.User ||
			o.Properties["Computer"] != r.Computer || o.String() != r.MessageData {
			t.Errorf("unexpected information properties: %#v", o)
		}
	}
	s := NewSerializer()
	defer s.Close()
	data, err := s.SerializeRaw(r)
	if err != nil || !strings.Contains(string(data), "<LST><S>tag1</S><S>tag2</S></LST>") {
		t.Fatalf("missing tags: %s, %v", data, err)
	}
}

func TestInformationStreamMarker(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	r := objects.InformationRecord{TimeGenerated: informationTime}
	const marker = `<MS><B N="WriteInformationStream">true</B></MS>`
	for _, tc := range []struct {
		encode func(any) ([]byte, error)
		value  any
		stream bool
	}{
		{s.SerializeRaw, r, true},
		{s.SerializeRawUnsafe, &r, true},
		{s.Serialize, r, false},
		{s.SerializeRaw, []any{r}, false},
	} {
		got, err := tc.encode(tc.value)
		if err != nil || strings.Contains(string(got), marker) != tc.stream {
			t.Errorf("want stream marker %v, got %s, %v", tc.stream, got, err)
		}
	}
}

func TestRecordInvalidInformation(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	r := objects.InformationRecord{TimeGenerated: informationTime, ManagedThreadID: -1}
	if _, err := s.SerializeRaw(r); err == nil {
		t.Error("negative ManagedThreadId accepted")
	}
	r.ManagedThreadID = 0
	r.TimeGenerated = "not a date"
	if _, err := s.SerializeRaw(r); err == nil {
		t.Error("invalid TimeGenerated accepted")
	}
}

func TestRecordInvocation(t *testing.T) {
	t.Parallel()
	info := &objects.InvocationInfo{
		MyCommand: "Test-Record", ScriptLineNumber: 7, HistoryID: 1 << 34,
		BoundParameters: map[string]any{"id": 42}, UnboundArguments: []any{true},
		CommandOrigin: 1, ExpectingInput: true, PipelineLength: 3, PipelinePosition: 2,
		PipelineIterationInfo: []int{2, 3},
	}
	record := &objects.ErrorRecord{InvocationInfo: info, PipelineIterationInfo: []int{2, 3}}
	s := NewSerializer()
	defer s.Close()
	direct, err := s.SerializeRaw(record)
	if err != nil {
		t.Fatal(err)
	}
	converted, err := s.SerializeRaw(ErrorRecordToPSObject(record))
	if err != nil || string(direct) != string(converted) {
		t.Fatalf("different extended record encoding: %v", err)
	}
	for _, r := range []any{
		record,
		&objects.WarningRecord{InvocationInfo: info},
		&objects.DebugRecord{InvocationInfo: info},
		&objects.VerboseRecord{InvocationInfo: info},
	} {
		o := roundTripRecord(t, r)
		flag, iterations := "InformationalRecord_SerializeInvocationInfo", "InformationalRecord_PipelineIterationInfo"
		if r == record {
			flag, iterations = extendedFlag, "PipelineIterationInfo"
		}
		checkInvocationState(t, o, r, iterations)
		if o.Members[flag] != true || o.Members[iterations] == nil || o.Members["InvocationInfo_InvocationName"] != info.MyCommand ||
			o.Members["InvocationInfo_HistoryId"] != info.HistoryID || o.Members["InvocationInfo_ScriptLineNumber"] != int32(7) ||
			o.Members["InvocationInfo_BoundParameters"] == nil || o.Members["InvocationInfo_UnboundArguments"] == nil {
			t.Errorf("incomplete invocation for %T", r)
		}
	}
	info.CommandOrigin = 0
	o := roundTripRecord(t, record)
	if origin := o.Members["InvocationInfo_CommandOrigin"].(*PSObject); origin.Value != int32(0) || origin.ToString != "Runspace" {
		t.Fatal("missing runspace origin")
	}
}

func TestErrorCategoryValues(t *testing.T) {
	t.Parallel()
	// MS-PSRP 2.2.3.9 lists values 0 through 22 and 25. Preserve the
	// additional categories exposed by PowerShell at their assigned indices.
	for want, category := range []objects.ErrorCategory{
		objects.ErrorCategoryNotSpecified, objects.ErrorCategoryOpenError, objects.ErrorCategoryCloseError,
		objects.ErrorCategoryDeviceError, objects.ErrorCategoryDeadlockDetected, objects.ErrorCategoryInvalidArgument,
		objects.ErrorCategoryInvalidData, objects.ErrorCategoryInvalidOperation, objects.ErrorCategoryInvalidResult,
		objects.ErrorCategoryInvalidType, objects.ErrorCategoryMetadataError, objects.ErrorCategoryNotImplemented,
		objects.ErrorCategoryNotInstalled, objects.ErrorCategoryObjectNotFound, objects.ErrorCategoryOperationStopped,
		objects.ErrorCategoryOperationTimeout, objects.ErrorCategorySyntaxError, objects.ErrorCategoryParserError,
		objects.ErrorCategoryPermissionDenied, objects.ErrorCategoryResourceBusy, objects.ErrorCategoryResourceExists,
		objects.ErrorCategoryResourceUnavailable, objects.ErrorCategoryReadError, objects.ErrorCategoryWriteError,
		objects.ErrorCategoryFromStdErr, objects.ErrorCategorySecurityError, objects.ErrorCategoryProtocolError,
		objects.ErrorCategoryConnectionError, objects.ErrorCategoryAuthenticationError, objects.ErrorCategoryLimitsExceeded,
		objects.ErrorCategoryQuotaExceeded, objects.ErrorCategoryNotEnabled,
	} {
		record := objects.ErrorRecord{CategoryInfo: objects.CategoryInfo{Category: category}}
		if got := roundTripRecord(t, record).Members["ErrorCategory_Category"]; got != int32(want) {
			t.Errorf("category %d encoded as %v", want, got)
		}
	}
}

func TestRecordCyclicException(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	var r objects.ErrorRecord
	r.Exception.InnerException = &r.Exception
	if _, err := s.SerializeRaw(&r); !errors.Is(err, ErrMaxRecursionDepth) {
		t.Fatalf("cycle: %v", err)
	}
}

func checkInvocationState(t *testing.T, o *PSObject, r any, iterations string) {
	t.Helper()
	origin := o.Members["InvocationInfo_CommandOrigin"].(*PSObject)
	if origin.Value != int32(1) || origin.ToString != "Internal" ||
		o.Members["InvocationInfo_ExpectingInput"] != true || o.Members["InvocationInfo_PipelineLength"] != int32(3) ||
		o.Members["InvocationInfo_PipelinePosition"] != int32(2) {
		t.Errorf("wrong invocation state for %T", r)
	}
	for _, key := range []string{iterations, "InvocationInfo_PipelineIterationInfo"} {
		if !reflect.DeepEqual(o.Members[key], []any{int32(2), int32(3)}) {
			t.Errorf("%T %s = %#v", r, key, o.Members[key])
		}
	}
}
