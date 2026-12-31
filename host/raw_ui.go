package host

import (
	"context"
	"errors"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// RawUI is an optional HostUI capability. Console returns a current snapshot.
// Implement ConsoleWriter, Keyboard and ScreenBuffer only as needed.
type RawUI interface {
	Console() objects.Console
}

// ConsoleWriter handles the writable subset of the console properties.
type ConsoleWriter interface {
	SetForegroundColor(int32) error
	SetBackgroundColor(int32) error
	SetCursorPosition(objects.Coordinates) error
	SetWindowPosition(objects.Coordinates) error
	SetCursorSize(int32) error
	SetBufferSize(objects.Size) error
	SetWindowSize(objects.Size) error
	SetWindowTitle(string) error
}

// Keyboard is opt-in. ReadKey should stop waiting when ctx is canceled.
type Keyboard interface {
	KeyAvailable() (bool, error)
	ReadKey(ctx context.Context, options int32) (KeyInfo, error)
	FlushInputBuffer() error
}

// KeyInfo describes a single UTF-16 key event (MS-PSRP 2.2.3.26).
type KeyInfo struct {
	VirtualKeyCode  int32
	Character       serialization.Char
	ControlKeyState int32
	KeyDown         bool
}

func (h *CallbackHandler) rawCall(ctx context.Context, call *RemoteHostCall) (any, error) {
	if h.host == nil {
		return nil, errors.ErrUnsupported
	}
	raw, ok := h.host.UI().(RawUI)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	switch {
	case call.MethodID >= MethodIDSetBufferContents1:
		return bufferCall(raw, call)
	case call.MethodID >= MethodIDGetKeyAvailable:
		return keyboardCall(ctx, raw, call)
	case !call.MethodID.returnsValue():
		return nil, setConsoleProperty(raw, call)
	case len(call.MethodParameters) != 0:
		return nil, errArguments
	default:
		return consoleProperty(raw.Console(), call.MethodID), nil
	}
}

func consoleProperty(c objects.Console, method MethodID) any {
	switch method {
	case MethodIDGetForegroundColor:
		return c.ForegroundColor
	case MethodIDGetBackgroundColor:
		return c.BackgroundColor
	case MethodIDGetCursorPosition:
		return c.CursorPosition
	case MethodIDGetWindowPosition:
		return c.WindowPosition
	case MethodIDGetCursorSize:
		return c.CursorSize
	case MethodIDGetBufferSize:
		return c.BufferSize
	case MethodIDGetWindowSize:
		return c.WindowSize
	case MethodIDGetWindowTitle:
		return c.WindowTitle
	case MethodIDGetMaxWindowSize:
		return c.MaxWindowSize
	default:
		return c.MaxPhysicalWindowSize
	}
}

func setConsoleProperty(raw RawUI, call *RemoteHostCall) error {
	ui, ok := raw.(ConsoleWriter)
	if !ok {
		return errors.ErrUnsupported
	}
	v, ok := single[any](call.MethodParameters)
	if !ok {
		return errArguments
	}
	switch call.MethodID {
	case MethodIDSetForegroundColor, MethodIDSetBackgroundColor:
		color, valid := consoleColor(v)
		if !valid {
			return errArguments
		}
		if call.MethodID == MethodIDSetForegroundColor {
			return ui.SetForegroundColor(color)
		}
		return ui.SetBackgroundColor(color)
	case MethodIDSetCursorSize:
		if size, valid := v.(int32); valid && size >= 0 && size <= 100 {
			return ui.SetCursorSize(size)
		}
	case MethodIDSetWindowTitle:
		if title, valid := v.(string); valid {
			return ui.SetWindowTitle(title)
		}
	default:
		return setGeometry(ui, call.MethodID, v)
	}
	return errArguments
}

func setGeometry(ui ConsoleWriter, method MethodID, value any) error {
	switch method {
	case MethodIDSetCursorPosition, MethodIDSetWindowPosition:
		position, ok := coordinates(value)
		if !ok {
			return errArguments
		}
		if method == MethodIDSetCursorPosition {
			return ui.SetCursorPosition(position)
		}
		return ui.SetWindowPosition(position)
	default:
		width, w := field[int32](value, "width")
		height, h := field[int32](value, "height")
		if !w || !h {
			return errArguments
		}
		size := objects.Size{Width: width, Height: height}
		if method == MethodIDSetBufferSize {
			return ui.SetBufferSize(size)
		}
		return ui.SetWindowSize(size)
	}
}

func keyboardCall(ctx context.Context, raw RawUI, call *RemoteHostCall) (any, error) {
	keyboard, ok := raw.(Keyboard)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	if call.MethodID == MethodIDReadKey {
		options, valid := single[int32](call.MethodParameters)
		if !valid {
			return nil, errArguments
		}
		key, err := keyboard.ReadKey(ctx, options)
		if err != nil {
			return nil, err
		}
		return &serialization.PSObject{Members: map[string]any{
			"virtualKeyCode": key.VirtualKeyCode, "character": key.Character,
			"controlKeyState": key.ControlKeyState, "keyDown": key.KeyDown,
		}}, nil
	}
	if len(call.MethodParameters) != 0 {
		return nil, errArguments
	}
	if call.MethodID == MethodIDFlushInputBuffer {
		return nil, keyboard.FlushInputBuffer()
	}
	return keyboard.KeyAvailable()
}

func field[T any](value any, key string) (T, bool) {
	obj, ok := value.(*serialization.PSObject)
	if !ok || obj == nil {
		var zero T
		return zero, false
	}
	raw, _ := obj.Get(key)
	v, ok := raw.(T)
	return v, ok
}

func coordinates(value any) (objects.Coordinates, bool) {
	x, xOK := field[int32](value, "x")
	y, yOK := field[int32](value, "y")
	return objects.Coordinates{X: x, Y: y}, xOK && yOK
}

func consoleColor(value any) (int32, bool) {
	color, ok := value.(int32)
	return color, ok && color >= 0 && color <= 15
}
