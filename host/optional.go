package host

import (
	"errors"
	"fmt"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// Info reports only the capabilities the application has explicitly provided.
func Info(h Host) *objects.HostInfo {
	_, null := h.(*NullHost)
	if h == nil || null {
		return &objects.HostInfo{IsHostNull: true, IsHostUINull: true, IsHostRawUINull: true}
	}
	ui := h.UI()
	info := &objects.HostInfo{IsHostUINull: ui == nil, IsHostRawUINull: true}
	if raw, ok := ui.(RawUI); ok {
		info.IsHostRawUINull = false
		info.HostDefaultData = raw.Console().DefaultData()
	}
	return info
}

// NestedPrompt is an optional Host capability for interactive debugging.
type NestedPrompt interface {
	EnterNestedPrompt() error
	ExitNestedPrompt() error
}

// ApplicationObserver receives lifecycle notifications on the Host.
type ApplicationObserver interface {
	NotifyBeginApplication()
	NotifyEndApplication()
}

// ExitHandler receives the requested exit code. Only the application decides
// whether to stop its process.
type ExitHandler interface {
	SetShouldExit(code int32)
}

func (h *CallbackHandler) notify(call *RemoteHostCall) error {
	if call.MethodID == MethodIDSetShouldExit {
		code, ok := single[int32](call.MethodParameters)
		if !ok {
			return errArguments
		}
		if handler, ok := h.host.(ExitHandler); ok {
			handler.SetShouldExit(code)
		}
		return nil
	}
	if len(call.MethodParameters) != 0 {
		return errArguments
	}
	switch call.MethodID {
	case MethodIDEnterNestedPrompt, MethodIDExitNestedPrompt:
		prompt, ok := h.host.(NestedPrompt)
		if !ok {
			return errors.ErrUnsupported
		}
		if call.MethodID == MethodIDEnterNestedPrompt {
			return prompt.EnterNestedPrompt()
		}
		return prompt.ExitNestedPrompt()
	case MethodIDNotifyBeginApplication, MethodIDNotifyEndApplication:
		if app, ok := h.host.(ApplicationObserver); ok {
			if call.MethodID == MethodIDNotifyBeginApplication {
				app.NotifyBeginApplication()
			} else {
				app.NotifyEndApplication()
			}
		}
	}
	return nil
}

// InteractiveSession lets the embedding Host own its runspace stack. PSRP
// passes the runspace representation through without interpreting it.
type InteractiveSession interface {
	PushRunspace(runspace any) error
	PopRunspace() error
	IsRunspacePushed() (bool, error)
	GetRunspace() (any, error)
}

func (h *CallbackHandler) interactiveSession(call *RemoteHostCall) (any, error) {
	session, ok := h.host.(InteractiveSession)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	args := call.MethodParameters
	if call.MethodID == MethodIDPushRunspace {
		if len(args) != 1 {
			return nil, errArguments
		}
		return nil, session.PushRunspace(args[0])
	}
	if len(args) != 0 {
		return nil, errArguments
	}
	switch call.MethodID {
	case MethodIDPopRunspace:
		return nil, session.PopRunspace()
	case MethodIDGetIsRunspacePushed:
		return session.IsRunspacePushed()
	default:
		return session.GetRunspace()
	}
}

// ColorWriter optionally preserves the two System.ConsoleColor arguments.
// Other HostUI implementations receive the text through Write or WriteLine.
type ColorWriter interface {
	WriteColor(foreground, background int32, text string, newline bool)
}

func (h *CallbackHandler) writeColor(call *RemoteHostCall) error {
	args := call.MethodParameters
	if len(args) != 3 {
		return errArguments
	}
	fg, fgOK := consoleColor(args[0])
	bg, bgOK := consoleColor(args[1])
	text, ok := args[2].(string)
	if !ok || !fgOK || !bgOK {
		return errArguments
	}
	if h.host == nil {
		return nil
	}
	ui := h.host.UI()
	newline := call.MethodID == MethodIDWriteLine3
	if writer, ok := ui.(ColorWriter); ok {
		writer.WriteColor(fg, bg, text, newline)
	} else if ui != nil {
		if newline {
			ui.WriteLine(text)
		} else {
			ui.Write(text)
		}
	}
	return nil
}

// MultipleChoice is the optional multi-select overload on HostUI.
type MultipleChoice interface {
	PromptForChoiceMultipleSelection(
		caption, message string, choices []ChoiceDescription, defaults []int32,
	) ([]int32, error)
}

func (h *CallbackHandler) multipleChoice(caption, message string, choices []ChoiceDescription, raw any) (any, error) {
	if h.host == nil {
		return nil, errors.ErrUnsupported
	}
	ui, ok := h.host.UI().(MultipleChoice)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	values, err := choiceDefaults(raw)
	if err != nil {
		return nil, err
	}
	defaults := make([]int32, len(values))
	for i, v := range values {
		index, ok := v.(int32)
		if !ok || index < 0 || int(index) >= len(choices) {
			return nil, errArguments
		}
		defaults[i] = index
	}
	selected, err := ui.PromptForChoiceMultipleSelection(caption, message, choices, defaults)
	if err != nil {
		return nil, err
	}
	for _, index := range selected {
		if index < 0 || int(index) >= len(choices) {
			return nil, fmt.Errorf("choice index %d is outside the list", index)
		}
	}
	return intCollection(selected), nil
}

// PowerShell can supply the defaults as an Int32 array or a collection.
func choiceDefaults(value any) ([]any, error) {
	if values, ok := value.([]any); ok || value == nil {
		return values, nil
	}
	dims, ok := field[[]any](value, lengths)
	if !ok || len(dims) != 1 {
		return nil, errArguments
	}
	n, countOK := dims[0].(int32)
	items, valuesOK := field[[]any](value, elements)
	if !countOK || !valuesOK || int(n) != len(items) {
		return nil, errArguments
	}
	return items, nil
}

func intCollection(values []int32) *serialization.TypedList {
	items := make([]any, len(values))
	for i, v := range values {
		items[i] = v
	}
	return &serialization.TypedList{TypeNames: []string{listType, objectType}, Items: items}
}

var errArguments = errors.New("invalid PSRP host method arguments")

func single[T any](args []any) (T, bool) {
	if len(args) != 1 {
		var zero T
		return zero, false
	}
	v, ok := args[0].(T)
	return v, ok
}
