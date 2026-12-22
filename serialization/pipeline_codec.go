package serialization

import (
	"fmt"
	"strings"

	"github.com/smnsjas/go-psrpcore/objects"
)

const pipelineNestedAttr = "IsNested"

const psObjectListTypeName = "System.Collections.Generic.List`1[[System.Management.Automation.PSObject, " +
	"System.Management.Automation, Version=3.0.0.0, Culture=neutral, PublicKeyToken=31bf3856ad364e35]]"

// PowerShellToPSObject converts the requested pipeline into the CREATE_PIPELINE
// property bag. Invalid settings cause serialization of the result to fail.
func PowerShellToPSObject(p *objects.PowerShell) *PSObject {
	apartmentNames := [...]string{"STA", "MTA", "Unknown"}
	if p.ApartmentState < 0 || p.ApartmentState >= len(apartmentNames) {
		return &PSObject{encodeErr: fmt.Errorf("unsupported PowerShell apartment state %d", p.ApartmentState)}
	}
	if p.RemoteStreamOptions < 0 || p.RemoteStreamOptions > 15 {
		return &PSObject{encodeErr: fmt.Errorf("unsupported PowerShell remote stream options %d", p.RemoteStreamOptions)}
	}
	commands := make([]any, len(p.Commands))
	for i := range p.Commands {
		commands[i] = CommandToPSObject(&p.Commands[i])
	}
	var history any
	if p.History != nil {
		history = *p.History
	}
	powerShell := remotingProperties(
		remotingProperty{pipelineNestedAttr, p.IsNested},
		remotingProperty{"ExtraCmds", nil},
		remotingProperty{"Cmds", newPSObjectList(commands)},
		remotingProperty{"History", history},
		remotingProperty{"RedirectShellErrorOutputPipe", p.RedirectShellErrorOutputToOutput},
	)
	return remotingProperties(
		remotingProperty{"NoInput", p.NoInput},
		remotingProperty{"ApartmentState", &PSRPEnum{
			Type:     "System.Threading.ApartmentState",
			Value:    int32(p.ApartmentState),
			ToString: apartmentNames[p.ApartmentState],
		}},
		remotingProperty{"RemoteStreamOptions", &PSRPEnum{
			Type:     "System.Management.Automation.RemoteStreamOptions",
			Value:    int32(p.RemoteStreamOptions),
			ToString: streamOptionsName(p.RemoteStreamOptions),
		}},
		remotingProperty{"AddToHistory", p.AddToHistory},
		remotingProperty{"HostInfo", HostInfoToPSObject(p.HostInfo)},
		remotingProperty{"PowerShell", powerShell},
		remotingProperty{pipelineNestedAttr, p.IsNested},
	)
}

type remotingProperty struct {
	name  string
	value any
}

func remotingProperties(properties ...remotingProperty) *PSObject {
	object := &PSObject{
		Members:           make(map[string]any, len(properties)),
		OrderedMemberKeys: make([]string, 0, len(properties)),
	}
	for _, prop := range properties {
		object.Members[prop.name] = prop.value
		object.OrderedMemberKeys = append(object.OrderedMemberKeys, prop.name)
	}
	return object
}

func newPSObjectList(items []any) *TypedList {
	return &TypedList{TypeNames: []string{psObjectListTypeName, typeNameObject}, Items: items}
}

func streamOptionsName(options int) string {
	if options == 0 {
		return "0"
	}
	if options == 15 {
		return "AddInvocationInfo"
	}
	var parts []string
	for i, stream := range []string{
		"AddInvocationInfoToErrorRecord",
		"AddInvocationInfoToWarningRecord",
		"AddInvocationInfoToDebugRecord",
		"AddInvocationInfoToVerboseRecord",
	} {
		if options&(1<<i) != 0 {
			parts = append(parts, stream)
		}
	}
	return strings.Join(parts, ", ")
}

// HostInfoToPSObject converts the HostInfo advertised to the peer.
func HostInfoToPSObject(info *objects.HostInfo) *PSObject {
	if info == nil {
		info = &objects.HostInfo{
			IsHostNull: true, IsHostUINull: true, IsHostRawUINull: true, UseRunspaceHost: true,
		}
	}
	if info.HostDefaultData != nil && len(info.HostDefaultData.Data) > 0 {
		return &PSObject{encodeErr: fmt.Errorf("custom PSRP host default data is not supported")}
	}
	return remotingProperties(
		remotingProperty{"_isHostNull", info.IsHostNull},
		remotingProperty{"_isHostUINull", info.IsHostUINull},
		remotingProperty{"_isHostRawUINull", info.IsHostRawUINull},
		remotingProperty{"_useRunspaceHost", info.UseRunspaceHost},
	)
}

// CommandToPSObject converts a command into PowerShell's remoting property bag.
// Invalid settings cause serialization of the result to fail.
func CommandToPSObject(c *objects.Command) *PSObject {
	params := make([]any, len(c.Parameters))
	for i := range c.Parameters {
		params[i] = CommandParameterToPSObject(&c.Parameters[i])
	}
	var useLocalScope any
	if c.UseLocalScopeSet || c.UseLocalScope {
		useLocalScope = c.UseLocalScope
	}

	const pipelineResult = "System.Management.Automation.Runspaces.PipelineResultTypes"
	none := &PSRPEnum{Type: pipelineResult, Value: 0, ToString: "None"}
	output := &PSRPEnum{Type: pipelineResult, Value: 1, ToString: "Output"}
	errorStream := &PSRPEnum{Type: pipelineResult, Value: 2, ToString: "Error"}
	legacyFrom, legacyTo := none, none
	mergeError, mergeOther := none, none
	switch strings.ToLower(c.MergeMyResult) {
	case "", "none":
	case "error":
		legacyFrom, legacyTo = errorStream, output
		mergeError = output
	case "all":
		mergeError, mergeOther = output, output
	default:
		return &PSObject{encodeErr: fmt.Errorf("unsupported pipeline result merge %q", c.MergeMyResult)}
	}
	return remotingProperties(
		remotingProperty{"Cmd", c.Name},
		remotingProperty{"IsScript", c.IsScript},
		remotingProperty{"UseLocalScope", useLocalScope},
		remotingProperty{"MergeMyResult", legacyFrom},
		remotingProperty{"MergeToResult", legacyTo},
		remotingProperty{"MergePreviousResults", none},
		remotingProperty{"MergeError", mergeError},
		remotingProperty{"MergeWarning", mergeOther},
		remotingProperty{"MergeVerbose", mergeOther},
		remotingProperty{"MergeDebug", mergeOther},
		remotingProperty{"MergeInformation", mergeOther},
		remotingProperty{"Args", newPSObjectList(params)},
	)
}

// CommandParameterToPSObject preserves the name and value of a command argument.
// A nil name marks a positional argument, including explicit null arguments.
func CommandParameterToPSObject(p *objects.CommandParameter) *PSObject {
	var name any
	if p.Name != "" {
		name = p.Name
	}
	return remotingProperties(remotingProperty{"N", name}, remotingProperty{"V", p.Value})
}
