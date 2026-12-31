package serialization

import (
	"fmt"

	"github.com/smnsjas/go-psrpcore/objects"
)

// HostInfoToPSObject converts the HostInfo advertised to the peer.
func HostInfoToPSObject(info *objects.HostInfo) *PSObject {
	if info == nil {
		info = &objects.HostInfo{
			IsHostNull: true, IsHostUINull: true, IsHostRawUINull: true, UseRunspaceHost: true,
		}
	}
	obj := remotingProperties(
		remotingProperty{"_isHostNull", info.IsHostNull},
		remotingProperty{"_isHostUINull", info.IsHostUINull},
		remotingProperty{"_isHostRawUINull", info.IsHostRawUINull},
		remotingProperty{"_useRunspaceHost", info.UseRunspaceHost},
	)
	if defaults := info.HostDefaultData; defaults != nil && len(defaults.Data) != 0 {
		const key = "_hostDefaultData"
		obj.Members[key], obj.encodeErr = hostDefaults(defaults.Data)
		obj.OrderedMemberKeys = append(obj.OrderedMemberKeys, key)
	}
	return obj
}

// The key in the remoting dictionary is the position in this table, not the
// property name. Each entry identifies its .NET type separately from its value.
func hostDefaults(data map[string]any) (*PSObject, error) {
	const (
		cursorType = "System.Int32"
		titleType  = "System.String"
		color      = "System.ConsoleColor"
		coords     = "System.Management.Automation.Host.Coordinates"
		size       = "System.Management.Automation.Host.Size"
	)
	fields := [...]struct{ name, typ string }{
		{"ForegroundColor", color}, {"BackgroundColor", color},
		{"CursorPosition", coords}, {"WindowPosition", coords},
		{"CursorSize", cursorType}, {"BufferSize", size},
		{"WindowSize", size}, {"MaxWindowSize", size},
		{"MaxPhysicalWindowSize", size}, {"WindowTitle", titleType},
	}
	if len(data) != len(fields) {
		return nil, fmt.Errorf("host defaults require %d settings, got %d", len(fields), len(data))
	}
	entries := make(Dictionary, len(fields))
	for i, field := range fields {
		value := data[field.name]
		var valid bool
		switch field.typ {
		case color:
			v, ok := value.(int32)
			valid = ok && v >= 0 && v <= 15
		case coords:
			_, valid = value.(objects.Coordinates)
		case size:
			_, valid = value.(objects.Size)
		case cursorType:
			v, ok := value.(int32)
			valid = ok && v >= 0 && v <= 100
		case titleType:
			_, valid = value.(string)
		}
		if !valid {
			return nil, fmt.Errorf("invalid host setting %s, expected %s", field.name, field.typ)
		}
		entries[i] = DictionaryEntry{Key: int32(i), Value: remotingProperties(
			remotingProperty{"T", field.typ}, remotingProperty{"V", value},
		)}
	}
	return remotingProperties(remotingProperty{"data", entries}), nil
}
