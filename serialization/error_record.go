package serialization

import (
	"math"

	"github.com/smnsjas/go-psrpcore/objects"
)

// ErrorRecordToPSObject converts an ErrorRecord to a PSObject for serialization
func ErrorRecordToPSObject(err *objects.ErrorRecord) *PSObject {
	props := make(map[string]interface{})

	// Exception
	if err.Exception.Type != "" || err.Exception.Message != "" {
		exProps := make(map[string]interface{})
		if err.Exception.Type != "" {
			exProps["Type"] = err.Exception.Type
		}
		if err.Exception.Message != "" {
			exProps["Message"] = err.Exception.Message
		}
		if err.Exception.StackTrace != "" {
			exProps["StackTrace"] = err.Exception.StackTrace
		}
		props["Exception"] = &PSObject{
			TypeNames:  []string{"System.Management.Automation.RuntimeException"},
			Properties: exProps,
		}
	}

	// TargetObject
	if err.TargetObject != nil {
		props["TargetObject"] = err.TargetObject
	}

	// FullyQualifiedErrorId
	if err.FullyQualifiedErrorID != "" {
		props["FullyQualifiedErrorId"] = err.FullyQualifiedErrorID
	}

	if err.InvocationInfo != nil {
		props["InvocationInfo"] = invocationInfoToPSObject(err.InvocationInfo)
	}

	// CategoryInfo
	catProps := make(map[string]interface{})
	cat := int(err.CategoryInfo.Category)
	if cat < math.MinInt32 || cat > math.MaxInt32 {
		cat = int(objects.ErrorCategoryNotSpecified)
	}
	catProps["Category"] = int32(cat) // #nosec G115 -- bounds checked above
	if err.CategoryInfo.Activity != "" {
		catProps["Activity"] = err.CategoryInfo.Activity
	}
	if err.CategoryInfo.Reason != "" {
		catProps["Reason"] = err.CategoryInfo.Reason
	}
	props["CategoryInfo"] = &PSObject{
		TypeNames:  []string{"System.Management.Automation.ErrorCategoryInfo"},
		Properties: catProps,
	}

	return &PSObject{
		TypeNames:  []string{"System.Management.Automation.ErrorRecord", typeNameObject},
		Properties: props,
		ToString:   err.Exception.Message,
	}
}

func invocationInfoToPSObject(info *objects.InvocationInfo) *PSObject {
	props := make(map[string]any)
	if info.MyCommand != "" {
		props["MyCommand"] = info.MyCommand
	}
	if info.ScriptLineNumber > 0 {
		props["ScriptLineNumber"] = safeInt32(info.ScriptLineNumber)
	}
	if info.ScriptName != "" {
		props["ScriptName"] = info.ScriptName
	}
	return &PSObject{
		TypeNames:  []string{"System.Management.Automation.InvocationInfo"},
		Properties: props,
	}
}
