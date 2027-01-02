package serialization

import (
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/objects"
)

// NewPrimitiveDictionary copies application arguments into a PSPrimitiveDictionary
// (MS-PSRP 2.2.3.18). Values may be primitives, lists of primitives, or nested
// string-keyed dictionaries. A nil map represents null. Script blocks and secure
// strings are forbidden even when nested.
func NewPrimitiveDictionary(values map[string]any) (*PSObject, error) {
	return primitiveDictionary(values, 0)
}

func primitiveDictionary(values map[string]any, depth int) (*PSObject, error) {
	if values == nil {
		return nil, nil
	}
	if depth >= DefaultMaxRecursionDepth {
		return nil, ErrMaxRecursionDepth
	}
	out := make(map[string]any, len(values))
	for name, value := range values {
		var err error
		if child, ok := value.(map[string]any); ok {
			out[name], err = primitiveDictionary(child, depth+1)
		} else {
			out[name], err = primitiveArgument(value, true)
		}
		if err != nil {
			return nil, fmt.Errorf("application argument %q: %w", name, err)
		}
	}
	return &PSObject{
		TypeNames:     []string{"System.Management.Automation.PSPrimitiveDictionary", typeNameHashtable, typeNameObject},
		collectionTag: elemDCT, Value: out,
	}, nil
}

func primitiveArgument(value any, allowList bool) (any, error) {
	switch v := value.(type) {
	case nil, string, Char, bool, time.Time, UnspecifiedDateTime, time.Duration, TimeSpan,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64,
		Decimal, uuid.UUID, URI, VersionString, objects.Version, XMLDocument, objects.ProgressRecord:
		return v, nil
	case []byte:
		return slices.Clone(v), nil
	case objects.InformationRecord:
		if _, ok := v.MessageData.(string); !ok {
			return nil, fmt.Errorf("%w: expected a string information message", ErrUnsupportedType)
		}
		v.Tags = slices.Clone(v.Tags)
		return v, nil
	}
	rv := reflect.ValueOf(value)
	if allowList && (rv.Kind() == reflect.Array || rv.Kind() == reflect.Slice) {
		list := make([]any, rv.Len())
		for i := range list {
			item, err := primitiveArgument(rv.Index(i).Interface(), false)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			list[i] = item
		}
		return list, nil
	}
	return nil, fmt.Errorf("%w: primitive dictionary value %T", ErrUnsupportedType, value)
}
