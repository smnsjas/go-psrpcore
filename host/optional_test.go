package host

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// No test operation touches a real terminal or exits the test process.
type interactiveHost struct {
	*NullHost
	ui       HostUI
	events   []string
	code     int32
	runspace any
}

func (h *interactiveHost) UI() HostUI { return h.ui }
func (h *interactiveHost) EnterNestedPrompt() error {
	h.events = append(h.events, "enter")
	return nil
}
func (h *interactiveHost) ExitNestedPrompt() error {
	h.events = append(h.events, "exit")
	return nil
}
func (h *interactiveHost) SetShouldExit(code int32)        { h.code = code }
func (h *interactiveHost) NotifyBeginApplication()         { h.events = append(h.events, "begin") }
func (h *interactiveHost) NotifyEndApplication()           { h.events = append(h.events, "end") }
func (h *interactiveHost) PushRunspace(v any) error        { h.runspace = v; return nil }
func (h *interactiveHost) PopRunspace() error              { h.runspace = nil; return nil }
func (h *interactiveHost) IsRunspacePushed() (bool, error) { return h.runspace != nil, nil }
func (h *interactiveHost) GetRunspace() (any, error)       { return h.runspace, nil }

type guardedHost struct {
	*interactiveHost
	method MethodID
	deny   bool
}

func (h *guardedHost) BeforeRemotePrompt(_ context.Context, method MethodID) error {
	h.method = method
	if h.deny {
		return errors.New("local policy details")
	}
	return nil
}

func TestRemotePromptGuard(t *testing.T) {
	h := &guardedHost{interactiveHost: &interactiveHost{NullHost: NewNullHost(), ui: &NullHostUI{}}, deny: true}
	handler := NewCallbackHandler(h)
	for _, method := range []MethodID{
		MethodIDEnterNestedPrompt, MethodIDReadLine, MethodIDReadLineAsSecureString, MethodIDPrompt,
		MethodIDPromptForCredential1, MethodIDPromptForCredential2, MethodIDPromptForChoice,
		MethodIDPromptForChoiceMultipleSelection, MethodIDReadKey,
	} {
		got := handler.HandleCall(&RemoteHostCall{CallID: 5, MethodID: method})
		if h.method != method || !got.ExceptionRaised || got.ReturnValue != nil || len(h.events) != 0 {
			t.Errorf("failed to refuse %s before interaction", method)
		}
		if method == MethodIDReadLine {
			data, err := EncodeRemoteHostResponse(got)
			if err != nil || !bytes.Contains(data, []byte(`N="me"`)) || bytes.Contains(data, []byte("local policy")) {
				t.Fatalf("expected sanitized exception: %v", err)
			}
		}
	}
	h.deny = false
	if handler.HandleCall(&RemoteHostCall{MethodID: MethodIDReadLine}).ExceptionRaised || h.method != MethodIDReadLine {
		t.Fatal("allowed read failed")
	}
	handler.HandleCall(&RemoteHostCall{MethodID: MethodIDGetName})
	if h.method != MethodIDReadLine {
		t.Fatal("guard called for host identity")
	}
}

func TestOptionalHostCalls(t *testing.T) {
	h := &interactiveHost{NullHost: NewNullHost(), ui: &consoleUI{}}
	handler := NewCallbackHandler(h)
	runspace := &serialization.PSObject{Members: map[string]any{"Name": "remote"}}
	for _, tc := range []struct {
		method MethodID
		args   []any
		want   any
	}{
		{MethodIDNotifyBeginApplication, nil, nil},
		{MethodIDEnterNestedPrompt, nil, nil},
		{MethodIDPushRunspace, []any{runspace}, nil},
		{MethodIDGetIsRunspacePushed, nil, true},
		{MethodIDGetRunspace, nil, runspace},
		{MethodIDPopRunspace, nil, nil},
		{MethodIDGetIsRunspacePushed, nil, false},
		{MethodIDExitNestedPrompt, nil, nil},
		{MethodIDNotifyEndApplication, nil, nil},
		{MethodIDSetShouldExit, []any{int32(42)}, nil},
	} {
		call := &RemoteHostCall{CallID: 41, MethodID: tc.method, MethodParameters: tc.args}
		got := handler.HandleCall(call)
		if got.ExceptionRaised || got.ReturnValue != tc.want || call.RequiresResponse() != (tc.want != nil) {
			t.Fatalf("%s response = %+v, want %v", tc.method, got, tc.want)
		}
	}
	if h.code != 42 || !reflect.DeepEqual(h.events, []string{"begin", "enter", "exit", "end"}) {
		t.Fatalf("exit code = %d, events = %v", h.code, h.events)
	}
}

type consoleUI struct {
	NullHostUI
	key        KeyInfo
	console    objects.Console
	flushed    bool
	colored    string
	cells      CellArray
	area, clip Rectangle
	fill       BufferCell
	origin     objects.Coordinates
}

func (ui *consoleUI) Console() objects.Console         { return ui.console }
func (ui *consoleUI) SetForegroundColor(v int32) error { ui.console.ForegroundColor = v; return nil }
func (ui *consoleUI) SetBackgroundColor(v int32) error { ui.console.BackgroundColor = v; return nil }
func (ui *consoleUI) SetCursorSize(v int32) error      { ui.console.CursorSize = v; return nil }
func (ui *consoleUI) SetWindowTitle(v string) error    { ui.console.WindowTitle = v; return nil }
func (ui *consoleUI) SetCursorPosition(v objects.Coordinates) error {
	ui.console.CursorPosition = v
	return nil
}
func (ui *consoleUI) SetWindowPosition(v objects.Coordinates) error {
	ui.console.WindowPosition = v
	return nil
}
func (ui *consoleUI) SetBufferSize(v objects.Size) error                    { ui.console.BufferSize = v; return nil }
func (ui *consoleUI) SetWindowSize(v objects.Size) error                    { ui.console.WindowSize = v; return nil }
func (ui *consoleUI) KeyAvailable() (bool, error)                           { return !ui.flushed, nil }
func (ui *consoleUI) FlushInputBuffer() error                               { ui.flushed = true; return nil }
func (ui *consoleUI) ReadKey(ctx context.Context, _ int32) (KeyInfo, error) { return ui.key, ctx.Err() }
func (ui *consoleUI) WriteColor(fg, bg int32, text string, newline bool) {
	if fg == 5 && bg == 1 && newline {
		ui.colored = text
	}
}

// Pass every request through the wire codec, including geometry arguments.
func invokeConsole(t *testing.T, ui *consoleUI, method MethodID, args ...any) any {
	t.Helper()
	data, err := EncodeRemoteHostCall(&RemoteHostCall{CallID: 9, MethodID: method, MethodParameters: args})
	if err != nil {
		t.Fatal(err)
	}
	call, err := DecodeRemoteHostCall(data)
	if err != nil {
		t.Fatal(err)
	}
	h := &interactiveHost{NullHost: NewNullHost(), ui: ui}
	got := NewCallbackHandler(h).HandleCallContext(t.Context(), call)
	if got.ExceptionRaised {
		t.Fatalf("%s: %v", method, got.ReturnValue)
	}
	return got.ReturnValue
}

func TestReadKeyResponse(t *testing.T) {
	// Right Alt and Shift are independent bits (MS-PSRP 2.2.3.27).
	ui := &consoleUI{key: KeyInfo{VirtualKeyCode: 65, Character: 'A', ControlKeyState: 0x01 | 0x10, KeyDown: true}}
	value := invokeConsole(t, ui, MethodIDReadKey, int32(4))
	data, err := EncodeRemoteHostResponse(&RemoteHostResponse{CallID: 9, MethodID: MethodIDReadKey, ReturnValue: value})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		`<I32 N="virtualKeyCode">65</I32>`, `<C N="character">65</C>`,
		`<I32 N="controlKeyState">17</I32>`, `<B N="keyDown">true</B>`,
	} {
		if !bytes.Contains(data, []byte(field)) {
			t.Errorf("missing %s in %s", field, data)
		}
	}
}

func TestConsoleProperties(t *testing.T) {
	ui := &consoleUI{}
	for _, tc := range []struct {
		get, set MethodID
		value    any
	}{
		{MethodIDGetForegroundColor, MethodIDSetForegroundColor, int32(5)},
		{MethodIDGetBackgroundColor, MethodIDSetBackgroundColor, int32(1)},
		{MethodIDGetCursorSize, MethodIDSetCursorSize, int32(25)},
		{MethodIDGetWindowTitle, MethodIDSetWindowTitle, "Title"},
		{MethodIDGetCursorPosition, MethodIDSetCursorPosition, objects.Coordinates{X: 2, Y: 4}},
		{MethodIDGetWindowPosition, MethodIDSetWindowPosition, objects.Coordinates{X: 7, Y: 3}},
		{MethodIDGetWindowSize, MethodIDSetWindowSize, objects.Size{Width: 100, Height: 30}},
		{MethodIDGetBufferSize, MethodIDSetBufferSize, objects.Size{Width: 160, Height: 90}},
	} {
		invokeConsole(t, ui, tc.set, tc.value)
		if got := invokeConsole(t, ui, tc.get); got != tc.value {
			t.Errorf("%s returned %v, want %v", tc.get, got, tc.value)
		}
	}
	invokeConsole(t, ui, MethodIDWriteLine3, int32(5), int32(1), "colored")
	if ui.colored != "colored" {
		t.Error("colored line lost its attributes")
	}
	if invokeConsole(t, ui, MethodIDGetKeyAvailable) != true {
		t.Fatal("key unavailable before flush")
	}
	invokeConsole(t, ui, MethodIDFlushInputBuffer)
	if invokeConsole(t, ui, MethodIDGetKeyAvailable) != false {
		t.Fatal("key available after flush")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := NewCallbackHandler(&interactiveHost{NullHost: NewNullHost(), ui: ui})
	reply := h.HandleCallContext(ctx, &RemoteHostCall{MethodID: MethodIDReadKey, MethodParameters: []any{int32(6)}})
	if !reply.ExceptionRaised {
		t.Error("canceled ReadKey succeeded")
	}
}
