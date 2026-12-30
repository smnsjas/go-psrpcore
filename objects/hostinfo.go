package objects

// HostInfo represents the host information.
// It matches the structure expected by PowerShell deserializer (private fields).
type HostInfo struct {
	HostDefaultData *HostDefaultData `xml:"_hostDefaultData"`
	IsHostNull      bool             `xml:"_isHostNull"`
	IsHostUINull    bool             `xml:"_isHostUINull"`
	IsHostRawUINull bool             `xml:"_isHostRawUINull"`
	UseRunspaceHost bool             `xml:"_useRunspaceHost"`
}

// HostDefaultData holds console defaults. The current PSRP encoder rejects
// nonempty Data because it cannot yet encode the typed host settings.
type HostDefaultData struct {
	Data map[string]any `xml:"data>entry"`
}
