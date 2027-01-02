package serialization

import (
	"cmp"
	"fmt"
	"math"
	"strconv"

	"github.com/smnsjas/go-psrpcore/objects"
)

const (
	debugRecordType   = "System.Management.Automation.DebugRecord"
	warningRecordType = "System.Management.Automation.WarningRecord"
	verboseRecordType = "System.Management.Automation.VerboseRecord"
)

// Debug, warning and verbose share the InformationalRecord layout (MS-PSRP 2.2.3.16).
func (s *Serializer) serializeDiagnostic(kind, message string, info *objects.InvocationInfo, name *string) error {
	fields := []remotingProperty{
		{"InformationalRecord_Message", message},
		{"InformationalRecord_SerializeInvocationInfo", info != nil},
	}
	if info != nil {
		fields = appendInvocationInfo(fields, info, "InformationalRecord_PipelineIterationInfo", nil)
	}
	types := []string{kind, "System.Management.Automation.InformationalRecord", typeNameObject}
	return s.serializeRecord(name, types, message, fields)
}

// appendInvocationInfo writes the shared extended properties in MS-PSRP 2.2.3.15.1.
// Both iteration properties describe the same list.
func appendInvocationInfo(fields []remotingProperty, info *objects.InvocationInfo,
	iterationName string, iterations []int,
) []remotingProperty {
	if iterations == nil {
		iterations = info.PipelineIterationInfo
	}
	state := &TypedList{
		TypeNames: []string{"System.Int32[]", typeNameArray, typeNameObject},
		Items:     make([]any, len(iterations)),
	}
	for i, n := range iterations {
		state.Items[i] = safeInt32(n)
	}
	origin := &PSRPEnum{Type: "System.Management.Automation.CommandOrigin", Value: info.CommandOrigin}
	switch info.CommandOrigin {
	case 0:
		origin.ToString = "Runspace"
	case 1:
		origin.ToString = "Internal"
	default:
		origin.ToString = strconv.FormatInt(int64(info.CommandOrigin), 10)
	}
	return append(fields,
		remotingProperty{"InvocationInfo_BoundParameters", info.BoundParameters},
		remotingProperty{"InvocationInfo_UnboundArguments", info.UnboundArguments},
		remotingProperty{"InvocationInfo_CommandOrigin", origin},
		remotingProperty{"InvocationInfo_ExpectingInput", info.ExpectingInput},
		remotingProperty{"InvocationInfo_InvocationName", cmp.Or(info.InvocationName, info.MyCommand)},
		remotingProperty{"InvocationInfo_Line", info.Line},
		remotingProperty{"InvocationInfo_OffsetInLine", safeInt32(info.OffsetInLine)},
		remotingProperty{"InvocationInfo_HistoryId", info.HistoryID},
		remotingProperty{"InvocationInfo_PipelineIterationInfo", state},
		remotingProperty{"InvocationInfo_PipelineLength", info.PipelineLength},
		remotingProperty{"InvocationInfo_PipelinePosition", info.PipelinePosition},
		remotingProperty{"InvocationInfo_PSScriptRoot", info.PSScriptRoot},
		remotingProperty{"InvocationInfo_PSCommandPath", info.PSCommandPath},
		remotingProperty{"InvocationInfo_PositionMessage", info.PositionMessage},
		remotingProperty{"InvocationInfo_ScriptLineNumber", safeInt32(info.ScriptLineNumber)},
		remotingProperty{"InvocationInfo_ScriptName", info.ScriptName},
		remotingProperty{"SerializeExtent", false},
		remotingProperty{iterationName, state},
	)
}

// InformationRecord uses adapted properties, unlike InformationalRecord (MS-PSRP 2.2.2.26).
func (s *Serializer) serializeInformation(record *objects.InformationRecord, name *string) error {
	if record.ManagedThreadID < 0 || uint64(record.ManagedThreadID) > math.MaxUint32 {
		return fmt.Errorf("%w: ManagedThreadId outside UInt32", ErrInvalidCLIXML)
	}
	generated, err := parseDateTime(record.TimeGenerated)
	if err != nil {
		return fmt.Errorf("%w: invalid TimeGenerated: %w", ErrInvalidCLIXML, err)
	}
	const tagType = "System.Collections.Generic.List`1[[System.String, mscorlib, Version=4.0.0.0, " +
		"Culture=neutral, PublicKeyToken=b77a5c561934e089]]"
	tags := &TypedList{TypeNames: []string{tagType, typeNameObject}, Items: make([]any, len(record.Tags))}
	for i, tag := range record.Tags {
		tags.Items[i] = tag
	}
	// Do not stringify arbitrary data, which may include a protected value.
	message, isString := record.MessageData.(string)
	obj := &PSObject{
		TypeNames: []string{"System.Management.Automation.InformationRecord", typeNameObject},
		ToString:  message, ToStringSet: isString,
		Properties: map[string]any{
			"MessageData":     record.MessageData,
			"Source":          record.Source,
			"TimeGenerated":   generated,
			"Tags":            tags,
			"User":            record.User,
			"Computer":        record.Computer,
			"ProcessId":       record.ProcessID,
			"NativeThreadId":  record.NativeThreadID,
			"ManagedThreadId": uint32(record.ManagedThreadID),
		},
	}
	// The stream marker belongs to the INFORMATION_RECORD message, not to
	// an ordinary CLIXML value or a record nested inside another object.
	if s.rawPayload && s.depth == 1 {
		obj.Members = map[string]any{"WriteInformationStream": true}
	}
	return s.serializePSObject(obj, name)
}
