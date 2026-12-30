package serialization

import (
	"cmp"
	"fmt"
	"math"

	"github.com/smnsjas/go-psrpcore/objects"
)

const errorRecordType = "System.Management.Automation.ErrorRecord"

// ErrorRecordToPSObject converts an error to the extended members in MS-PSRP 2.2.3.15.
// Use PSObject.Get to read the fields, including the flattened ErrorCategory_* values.
func ErrorRecordToPSObject(record *objects.ErrorRecord) *PSObject {
	fields, message, err := errorRecordFields(record, nil)
	if err != nil {
		return &PSObject{encodeErr: err}
	}
	obj := remotingProperties(fields...)
	obj.TypeNames = []string{errorRecordType, typeNameObject}
	obj.ToString = message
	return obj
}

func (s *Serializer) serializeErrorRecord(record *objects.ErrorRecord, name *string) error {
	// The common case fits without allocating a member map or sorting its keys.
	var buf [14]remotingProperty
	fields, message, err := errorRecordFields(record, buf[:0])
	if err != nil {
		return err
	}
	return s.serializeRecord(name, []string{errorRecordType, typeNameObject}, message, fields)
}

func errorRecordFields(record *objects.ErrorRecord, fields []remotingProperty) ([]remotingProperty, string, error) {
	category := record.CategoryInfo
	if category.Category < math.MinInt32 || category.Category > math.MaxInt32 {
		return nil, "", fmt.Errorf("%w: error category outside Int32", ErrInvalidCLIXML)
	}
	message := record.Exception.Message
	if record.ErrorDetails != nil {
		message = cmp.Or(record.ErrorDetails.Message, message)
	}
	var invocation *PSObject
	if record.InvocationInfo != nil {
		invocation = invocationInfoToPSObject(record.InvocationInfo)
	}
	fields = append(fields,
		remotingProperty{"Exception", exceptionObject(&record.Exception, 0)},
		remotingProperty{"TargetObject", record.TargetObject},
		remotingProperty{"FullyQualifiedErrorId", record.FullyQualifiedErrorID},
		remotingProperty{"InvocationInfo", invocation},
		remotingProperty{"ErrorCategory_Category", int32(category.Category)},
		remotingProperty{"ErrorCategory_Activity", category.Activity},
		remotingProperty{"ErrorCategory_Reason", category.Reason},
		remotingProperty{"ErrorCategory_TargetName", category.TargetName},
		remotingProperty{"ErrorCategory_TargetType", category.TargetType},
		remotingProperty{"ErrorCategory_Message", message},
	)
	if details := record.ErrorDetails; details != nil {
		fields = append(fields,
			remotingProperty{"ErrorDetails_Message", details.Message},
			remotingProperty{"ErrorDetails_RecommendedAction", details.RecommendedAction},
		)
	}
	if record.ScriptStackTrace != "" {
		fields = append(fields, remotingProperty{"ErrorDetails_ScriptStackTrace", record.ScriptStackTrace})
	}
	extended := record.InvocationInfo != nil || len(record.PipelineIterationInfo) > 0
	fields = append(fields, remotingProperty{"SerializeExtendedInfo", extended})
	if extended {
		info := record.InvocationInfo
		if info == nil {
			info = &objects.InvocationInfo{}
		}
		fields = appendInvocationInfo(fields, info, "PipelineIterationInfo", record.PipelineIterationInfo)
	}
	return fields, message, nil
}

// Bound the conversion before the serializer's own recursion check runs.
func exceptionObject(ex *objects.ExceptionInfo, depth int) *PSObject {
	if depth >= DefaultMaxRecursionDepth {
		return &PSObject{encodeErr: ErrMaxRecursionDepth}
	}
	const base = "System.Exception"
	types := []string{base, typeNameObject}
	if ex.Type != "" && ex.Type != base {
		types = []string{ex.Type, base, typeNameObject}
	}
	props := map[string]any{"Message": ex.Message}
	if ex.StackTrace != "" {
		props["StackTrace"] = ex.StackTrace
	}
	if ex.InnerException != nil {
		props["InnerException"] = exceptionObject(ex.InnerException, depth+1)
	}
	return &PSObject{TypeNames: types, Properties: props, ToString: ex.Message}
}

func invocationInfoToPSObject(info *objects.InvocationInfo) *PSObject {
	return &PSObject{
		TypeNames: []string{"System.Management.Automation.InvocationInfo", typeNameObject},
		Properties: map[string]any{
			"MyCommand":        info.MyCommand,
			"ScriptLineNumber": safeInt32(info.ScriptLineNumber),
			"ScriptName":       info.ScriptName,
		},
	}
}
