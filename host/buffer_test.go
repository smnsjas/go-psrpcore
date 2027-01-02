package host

import (
	"errors"
	"reflect"
	"testing"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

func (ui *consoleUI) SetBufferContents(origin objects.Coordinates, cells CellArray) error {
	ui.origin, ui.cells = origin, cells
	return nil
}

func (ui *consoleUI) FillBuffer(area Rectangle, fill BufferCell) error {
	ui.area = area
	ui.cells = CellArray{1, 1, []BufferCell{fill}}
	return nil
}

func (ui *consoleUI) GetBufferContents(area Rectangle) (CellArray, error) {
	ui.area = area
	return ui.cells, nil
}

func (ui *consoleUI) ScrollBufferContents(source Rectangle, dest objects.Coordinates, clip Rectangle, fill BufferCell) error {
	ui.area, ui.origin = source, dest
	ui.clip, ui.fill = clip, fill
	return nil
}

func consoleRectangle() *serialization.PSObject {
	return &serialization.PSObject{Members: map[string]any{
		"left": int32(1), "right": int32(2), "top": int32(3), "bottom": int32(3),
	}}
}

func TestConsoleBuffer(t *testing.T) {
	rect := consoleRectangle()
	point := objects.Coordinates{X: 4, Y: 1}
	want := CellArray{1, 2, []BufferCell{{'a', 7, 0, 0}, {'b', 1, 2, 0}}}
	ui := &consoleUI{cells: want}
	value := invokeConsole(t, ui, MethodIDGetBufferContents, rect)
	if ui.area != (Rectangle{1, 3, 2, 3}) {
		t.Fatalf("requested area = %+v", ui.area)
	}
	array, ok := value.(*serialization.PSObject)
	if !ok {
		t.Fatalf("expected a cell array, got %T", value)
	}
	values, ok := field[*serialization.TypedList](array, elements)
	if !ok || len(values.Items) != 2 {
		t.Fatal("missing flattened cells")
	}
	for _, method := range []MethodID{MethodIDSetBufferContents1, MethodIDSetBufferContents2} {
		ui = &consoleUI{}
		invokeConsole(t, ui, method, point, array)
		if ui.origin != point || !reflect.DeepEqual(ui.cells, want) {
			t.Errorf("%s did not preserve the array", method)
		}
		invokeConsole(t, ui, method, rect, values.Items[0])
		if len(ui.cells.Cells) != 1 || ui.cells.Cells[0] != want.Cells[0] {
			t.Errorf("%s did not fill the rectangle", method)
		}
	}
	ui.origin = objects.Coordinates{}
	invokeConsole(t, ui, MethodIDScrollBufferContents, rect, point, rect, values.Items[1])
	if ui.origin != point || ui.clip != ui.area || ui.fill != want.Cells[1] {
		t.Errorf("scroll destination = %v", ui.origin)
	}
}

func TestRejectMalformedConsoleCalls(t *testing.T) {
	const huge = int32(1<<31 - 1)
	ui := &consoleUI{}
	h := NewCallbackHandler(&interactiveHost{NullHost: NewNullHost(), ui: ui})
	for _, tc := range []struct {
		method MethodID
		args   []any
	}{
		{MethodIDSetForegroundColor, []any{int32(16)}},
		{MethodIDSetCursorPosition, []any{&serialization.PSObject{}}},
		{MethodIDReadKey, nil},
		{MethodIDSetWindowTitle, []any{false}},
		{MethodIDGetBufferContents, []any{nil}},
		{MethodIDScrollBufferContents, nil},
	} {
		got := h.HandleCall(&RemoteHostCall{MethodID: tc.method, CallID: 17, MethodParameters: tc.args})
		if !got.ExceptionRaised {
			t.Errorf("%s accepted bad arguments", tc.method)
		}
	}
	for _, dims := range [][]any{{int32(1)}, {int32(-1), int32(-1)}, {huge, huge}, {int32(1), int32(1)}} {
		obj := &serialization.PSObject{Members: map[string]any{lengths: dims, elements: []any{nil}}}
		if _, err := decodeCellArray(obj); err == nil {
			t.Errorf("accepted malformed cells, dimensions %v", dims)
		}
	}
}

func TestScreenBufferRequiresOptIn(t *testing.T) {
	ui := struct {
		NullHostUI
		RawUI
	}{RawUI: &consoleUI{}}
	h := NewCallbackHandler(&interactiveHost{NullHost: NewNullHost(), ui: &ui})
	reply := h.HandleCall(&RemoteHostCall{
		MethodID: MethodIDGetBufferContents, CallID: 19, MethodParameters: []any{consoleRectangle()},
	})
	if !reply.ExceptionRaised || reply.ReturnValue != errors.ErrUnsupported.Error() {
		t.Errorf("expected an unsupported operation, got %+v", reply)
	}
}

func TestBufferCellWireForms(t *testing.T) {
	for _, kind := range []int32{-1, 0, 1, 2, 3} {
		cell := BufferCell{Character: '語', ForegroundColor: 15, BackgroundColor: 0, Type: kind}
		adapted, err := cell.PSObject()
		if kind < 0 || kind > 2 {
			if err == nil {
				t.Fatal("invalid cell type accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		values := roundTripParameters(t, cell, adapted)
		if len(values[0].(*serialization.PSObject).Members) != 4 || len(values[1].(*serialization.PSObject).Properties) != 4 {
			t.Fatal("expected extended host properties and adapted ordinary properties")
		}
		for _, value := range values {
			if got, ok := bufferCell(value); !ok || got != cell {
				t.Errorf("decoded cell = %+v, want %+v", got, cell)
			}
		}
	}
}
