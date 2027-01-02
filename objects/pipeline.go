package objects

// ScriptBlock represents a PowerShell ScriptBlock.
// Serialization: <SBK>text</SBK>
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
	Value any
}

// Command represents a single PowerShell command (cmdlet or script).
type Command struct {
	Name             string
	IsScript         bool
	UseLocalScope    bool
	UseLocalScopeSet bool   // Set to request an explicit false instead of the default scope.
	MergeMyResult    string // "None", "Error", or "All"; selected streams merge into output.
	Parameters       []CommandParameter
	Redirection      *CommandRedirection // When set, overrides the MergeMyResult preset.
}

// CommandRedirection carries the signed PipelineResultTypes values supplied
// by the higher layer. From and To are the legacy MergeMyResult and
// MergeToResult fields. Previous controls MergePreviousResults. Use values
// supported by the peer, since PowerShell versions differ from MS-PSRP 2.2.3.31.
type CommandRedirection struct {
	From, To, Previous                          int32
	Error, Warning, Verbose, Debug, Information int32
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
		ApartmentState:      2,  // Unknown
		RemoteStreamOptions: 15, // Include invocation info in all supported streams.
		HostInfo: &HostInfo{
			HostDefaultData: &HostDefaultData{Data: make(map[string]any)},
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

// AddParameter appends a parameter to the last command, or does nothing if
// there are no commands. An empty name denotes a positional argument.
func (p *PowerShell) AddParameter(name string, value any) {
	if len(p.Commands) == 0 {
		return
	}
	cmd := &p.Commands[len(p.Commands)-1]
	cmd.Parameters = append(cmd.Parameters, CommandParameter{Name: name, Value: value})
}

// ParameterMetadata represents metadata for a command parameter.
type ParameterMetadata struct {
	Name            string
	Type            string // e.g., "System.String"
	Aliases         []string
	SwitchParameter bool
	IsDynamic       bool
}

// CommandMetadata represents metadata for a discovered command.
type CommandMetadata struct {
	Name                string
	CommandType         int // 1=Alias, 2=Function, 4=Filter, 8=Cmdlet
	Namespace           string
	ResolvedCommandName string
	HelpURI             *string // nil when the command has no documentation URI.
	OutputTypes         []string
	Parameters          map[string]ParameterMetadata
}
