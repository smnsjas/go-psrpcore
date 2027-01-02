package host

import (
	"errors"
	"fmt"

	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

// ScreenBuffer explicitly opts a RawUI into remote console buffer operations.
// Implementations should expose only an isolated application-owned buffer.
type ScreenBuffer interface {
	FillBuffer(area Rectangle, fill BufferCell) error
	SetBufferContents(origin objects.Coordinates, cells CellArray) error
	GetBufferContents(area Rectangle) (CellArray, error)
	ScrollBufferContents(source Rectangle, destination objects.Coordinates, clip Rectangle, fill BufferCell) error
}

// Rectangle uses inclusive console coordinates.
type Rectangle struct{ Left, Top, Right, Bottom int32 }

// BufferCell is one UTF-16 console cell. Type is complete (0), leading (1) or trailing (2).
type BufferCell struct {
	Character                              serialization.Char
	ForegroundColor, BackgroundColor, Type int32
}

// CellArray stores a two-dimensional console array in row-major order.
type CellArray struct {
	Rows, Columns int32
	Cells         []BufferCell
}

func bufferCall(raw RawUI, call *RemoteHostCall) (any, error) {
	screen, ok := raw.(ScreenBuffer)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	args := call.MethodParameters
	switch call.MethodID {
	case MethodIDSetBufferContents1, MethodIDSetBufferContents2:
		return nil, setBuffer(screen, args)
	case MethodIDGetBufferContents:
		if len(args) != 1 {
			return nil, errArguments
		}
		area, valid := rectangle(args[0])
		if !valid {
			return nil, errArguments
		}
		cells, err := screen.GetBufferContents(area)
		if err != nil {
			return nil, err
		}
		return cells.encode()
	default:
		if len(args) != 4 {
			return nil, errArguments
		}
		source, a := rectangle(args[0])
		dest, b := coordinates(args[1])
		clip, c := rectangle(args[2])
		fill, d := bufferCell(args[3])
		if !a || !b || !c || !d {
			return nil, errArguments
		}
		return nil, screen.ScrollBufferContents(source, dest, clip, fill)
	}
}

// MS-PSRP 2.2.3.17 and Windows PowerShell number the two overloads in
// opposite order. Their first arguments have disjoint member names.
func setBuffer(screen ScreenBuffer, args []any) error {
	if len(args) != 2 {
		return errArguments
	}
	area, isArea := rectangle(args[0])
	origin, isPoint := coordinates(args[0])
	if isPoint == isArea {
		return errArguments
	}
	if isArea {
		cell, ok := bufferCell(args[1])
		if !ok {
			return errArguments
		}
		return screen.FillBuffer(area, cell)
	}
	cells, err := decodeCellArray(args[1])
	if err != nil {
		return err
	}
	return screen.SetBufferContents(origin, cells)
}

func rectangle(v any) (Rectangle, bool) {
	left, l := field[int32](v, "left")
	top, t := field[int32](v, "top")
	right, r := field[int32](v, "right")
	bottom, b := field[int32](v, "bottom")
	return Rectangle{left, top, right, bottom}, l && t && r && b
}

const (
	cellChar       = "character"
	objectType     = "System.Object"
	listType       = "System.Collections.ArrayList"
	cellForeground = "foregroundColor"
	cellBackground = "backgroundColor"
	cellType       = "bufferCellType"
	elements       = "mae"
	lengths        = "mal"
)

func bufferCell(v any) (BufferCell, bool) {
	char, a := field[serialization.Char](v, cellChar)
	fg, b := cellColor(v, cellForeground)
	bg, c := cellColor(v, cellBackground)
	kind, d := field[int32](v, cellType)
	if enum, ok := field[*serialization.PSObject](v, cellType); ok && enum != nil {
		kind, d = enum.Value.(int32)
	}
	cell := BufferCell{char, fg, bg, kind}
	return cell, a && b && c && d && cell.valid()
}

const consoleColorType = "System.ConsoleColor"

func cellColor(v any, name string) (int32, bool) {
	if value, ok := field[int32](v, name); ok {
		return value, true
	}
	color, ok := field[*serialization.PSObject](v, name)
	if typ, found := field[string](color, "T"); !ok || !found || typ != consoleColorType {
		return 0, false
	}
	return field[int32](color, "V")
}

// PSObject returns the adapted BufferCell properties for ordinary CLIXML
// (MS-PSRP 2.2.3.28). Host method calls use extended properties instead.
func (c BufferCell) PSObject() (*serialization.PSObject, error) {
	if !c.valid() {
		return nil, errArguments
	}
	color := func(v int32) *serialization.PSObject {
		return &serialization.PSObject{Members: map[string]any{"T": consoleColorType, "V": v}}
	}
	names := [...]string{"Complete", "Leading", "Trailing"}
	return &serialization.PSObject{
		TypeNames: []string{"System.Management.Automation.Host.BufferCell", "System.ValueType", objectType},
		Properties: map[string]any{
			cellChar: c.Character, cellForeground: color(c.ForegroundColor), cellBackground: color(c.BackgroundColor),
			cellType: &serialization.PSRPEnum{
				Type: "System.Management.Automation.Host.BufferCellType", Value: c.Type, ToString: names[c.Type],
			},
		},
	}, nil
}

func (c BufferCell) parameter() (*serialization.PSObject, error) {
	if !c.valid() {
		return nil, errArguments
	}
	return &serialization.PSObject{Members: map[string]any{
		cellChar: c.Character, cellForeground: c.ForegroundColor,
		cellBackground: c.BackgroundColor, cellType: c.Type,
	}}, nil
}

func (c BufferCell) valid() bool {
	return c.ForegroundColor >= 0 && c.ForegroundColor <= 15 &&
		c.BackgroundColor >= 0 && c.BackgroundColor <= 15 && c.Type >= 0 && c.Type <= 2
}

// Compare with the actual element count before allocating. Never size a
// slice from dimensions supplied by the remote peer.
func validShape(rows, cols int32, count int) bool {
	return rows >= 0 && cols >= 0 && int64(rows)*int64(cols) == int64(count)
}

func decodeCellArray(v any) (CellArray, error) {
	dims, ok := field[[]any](v, lengths)
	if !ok || len(dims) != 2 {
		return CellArray{}, errArguments
	}
	rows, a := dims[0].(int32)
	cols, b := dims[1].(int32)
	values, c := field[[]any](v, elements)
	if !a || !b || !c || !validShape(rows, cols, len(values)) {
		return CellArray{}, errArguments
	}
	cells := make([]BufferCell, len(values))
	for i, value := range values {
		cell, valid := bufferCell(value)
		if !valid {
			return CellArray{}, fmt.Errorf("%w: cell %d", errArguments, i)
		}
		cells[i] = cell
	}
	return CellArray{rows, cols, cells}, nil
}

func (a CellArray) encode() (*serialization.PSObject, error) {
	if !validShape(a.Rows, a.Columns, len(a.Cells)) {
		return nil, errArguments
	}
	values := make([]any, len(a.Cells))
	for i, cell := range a.Cells {
		value, err := cell.parameter()
		if err != nil {
			return nil, fmt.Errorf("%w: cell %d", err, i)
		}
		values[i] = value
	}
	return arrayObject([]int32{a.Rows, a.Columns}, values), nil
}

func arrayObject(dimensions []int32, values []any) *serialization.PSObject {
	dims := make([]any, len(dimensions))
	for i, n := range dimensions {
		dims[i] = n
	}
	return &serialization.PSObject{Members: map[string]any{
		elements: &serialization.TypedList{TypeNames: []string{listType, objectType}, Items: values},
		lengths: &serialization.TypedList{
			TypeNames: []string{"System.Int32[]", "System.Array", objectType}, Items: dims,
		},
	}}
}
