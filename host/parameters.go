package host

import (
	"fmt"
	"reflect"

	"github.com/smnsjas/go-psrpcore/serialization"
)

// TypedValue preserves the ECMA-335 type name of an element in a host list,
// collection ([]TypedValue) or object dictionary (map[string]TypedValue).
// The peer's type name is data and is never resolved to executable code.
type TypedValue struct {
	TypeName string
	Value    any
}

// Array is a host array flattened in row-major order, last index varying
// fastest. Dimensions are outermost first (MS-PSRP 2.2.6.1.4).
type Array struct {
	Dimensions []int32
	Elements   []any
}

// Object represents host-specific extended properties. Null fields are omitted.
type Object map[string]any

// The outer parameter list is positional. Only an explicitly typed inner
// list gets T/V elements. Ordinary CLIXML values retain their own encoding.
func encodeParameters[T any](values []T, depth int) ([]any, error) {
	out := make([]any, len(values))
	for i, v := range values {
		item, err := encodeParameter(v, depth)
		if err != nil {
			return nil, fmt.Errorf("host parameter %d: %w", i, err)
		}
		out[i] = item
	}
	return out, nil
}

func encodeParameter(value any, depth int) (any, error) {
	if depth >= serialization.DefaultMaxRecursionDepth {
		return nil, serialization.ErrMaxRecursionDepth
	}
	switch v := value.(type) {
	case TypedValue:
		return v.encode(depth)
	case []TypedValue:
		return encodeParameters(v, depth+1)
	case Array:
		if !v.valid() {
			return nil, errArguments
		}
		items, err := encodeParameters(v.Elements, depth+1)
		if err != nil {
			return nil, err
		}
		return arrayObject(v.Dimensions, items), nil
	case serialization.Dictionary:
		return encodeDictionary(v, depth+1)
	case map[string]TypedValue:
		return encodeFields(v, false, depth+1)
	case Object:
		members, err := encodeFields(v, true, depth+1)
		if err != nil {
			return nil, err
		}
		return &serialization.PSObject{Members: members}, nil
	case BufferCell:
		return v.parameter()
	case CellArray:
		return v.encode()
	case Rectangle:
		return &serialization.PSObject{Members: map[string]any{
			"left": v.Left, "right": v.Right, "top": v.Top, "bottom": v.Bottom,
		}}, nil
	default:
		return value, nil
	}
}

func encodeDictionary(entries serialization.Dictionary, depth int) (serialization.Dictionary, error) {
	out := make(serialization.Dictionary, len(entries))
	for i, entry := range entries {
		key, err := encodeParameter(entry.Key, depth)
		if err != nil {
			return nil, err
		}
		value, err := encodeParameter(entry.Value, depth)
		if err != nil {
			return nil, err
		}
		out[i] = serialization.DictionaryEntry{Key: key, Value: value}
	}
	return out, nil
}

func encodeFields[T any](fields map[string]T, omitNull bool, depth int) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	for key, v := range fields {
		if omitNull {
			rv := reflect.ValueOf(v)
			if !rv.IsValid() || rv.Kind() == reflect.Pointer && rv.IsNil() {
				continue
			}
		}
		value, err := encodeParameter(v, depth)
		if err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, nil
}

// Divide the observed count instead of multiplying untrusted dimensions.
func (a Array) valid() bool {
	count := len(a.Elements)
	zero := false
	for _, n := range a.Dimensions {
		switch {
		case n < 0:
			return false
		case n == 0:
			zero = true
		case count%int(n) != 0:
			return false
		default:
			count /= int(n)
		}
	}
	if zero {
		return count == 0
	}
	return len(a.Dimensions) > 0 && count == 1
}

func (v TypedValue) encode(depth int) (*serialization.PSObject, error) {
	if v.TypeName == "" {
		return nil, errArguments
	}
	item, err := encodeParameter(v.Value, depth+1)
	if err != nil {
		return nil, err
	}
	return &serialization.PSObject{Members: map[string]any{"T": v.TypeName, "V": item}}, nil
}
