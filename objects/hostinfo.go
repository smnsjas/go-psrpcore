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

// HostDefaultData holds the ten settings by their Console field names.
// Use Console.DefaultData to populate them with the correct types.
type HostDefaultData struct {
	Data map[string]any `xml:"data>entry"`
}

// Coordinates identifies a cell relative to the upper left of a console buffer.
type Coordinates struct{ X, Y int32 }

// Size measures a console region in character cells.
type Size struct{ Width, Height int32 }

// Console is a snapshot of the ten RawUI settings in MS-PSRP 2.2.3.14.
// Colors use System.ConsoleColor values (0–15). CursorSize is a percentage.
type Console struct {
	ForegroundColor, BackgroundColor                             int32
	CursorPosition, WindowPosition                               Coordinates
	CursorSize                                                   int32
	BufferSize, WindowSize, MaxWindowSize, MaxPhysicalWindowSize Size
	WindowTitle                                                  string
}

// DefaultData builds the settings advertised when a runspace pool opens.
func (c Console) DefaultData() *HostDefaultData {
	return &HostDefaultData{Data: map[string]any{
		"ForegroundColor": c.ForegroundColor, "BackgroundColor": c.BackgroundColor,
		"CursorPosition": c.CursorPosition, "WindowPosition": c.WindowPosition,
		"CursorSize": c.CursorSize, "WindowTitle": c.WindowTitle,
		"BufferSize": c.BufferSize, "WindowSize": c.WindowSize,
		"MaxWindowSize": c.MaxWindowSize, "MaxPhysicalWindowSize": c.MaxPhysicalWindowSize,
	}}
}
