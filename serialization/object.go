package serialization

import (
	"fmt"
)

// PSObject represents a PowerShell object with type information and properties.
type PSObject struct {
	TypeNames         []string
	Properties        map[string]interface{} // Adapted properties (Props)
	Members           map[string]interface{} // Extended properties (MS)
	OrderedMemberKeys []string               // Optional member serialization order
	ToString          string
	ToStringSet       bool        // Include ToString even when empty. Nonempty text is always included.
	Value             interface{} // Wrapped primitive, object, or collection

	encodeErr     error
	collectionTag string
	hasValue      bool // The wire object can explicitly wrap Nil.
}

// HasToString distinguishes an explicit empty display string from an absent one.
func (o *PSObject) HasToString() bool {
	return o != nil && (o.ToStringSet || o.ToString != "")
}

// Get looks up an extended or adapted property. Extended properties take precedence.
func (o *PSObject) Get(name string) (any, bool) {
	if o == nil {
		return nil, false
	}
	if value, ok := o.Members[name]; ok {
		return value, true
	}
	value, ok := o.Properties[name]
	return value, ok
}

// String returns the string representation of the PSObject.
// It prioritizes the ToString field, then the Value (if present),
// and finally attempts to extract Exception messages if it looks like an ErrorRecord.
func (o *PSObject) String() string {
	var seen map[*PSObject]bool
	for o != nil {
		if o.HasToString() {
			return o.ToString
		}
		if o.Value == nil || o.collectionTag != "" {
			return o.propertyString()
		}
		nested, wrapped := o.Value.(*PSObject)
		if !wrapped {
			return fmt.Sprint(o.Value)
		}
		if seen[o] {
			return o.propertyString()
		}
		if seen == nil {
			seen = make(map[*PSObject]bool)
		}
		seen[o] = true
		o = nested
	}
	return "<nil>"
}

func (o *PSObject) propertyString() string {
	if msg, ok := o.exceptionMessage(); ok {
		return msg
	}
	if value, found := o.Get("ExceptionAsErrorRecord"); found {
		if record, ok := value.(*PSObject); ok && record != nil {
			if msg, hasMessage := record.exceptionMessage(); hasMessage {
				return msg
			}
			if record.ToString != "" {
				return record.ToString
			}
		}
	}
	if len(o.TypeNames) > 0 {
		return o.TypeNames[0]
	}
	return "PSObject"
}

func (o *PSObject) exceptionMessage() (string, bool) {
	value, _ := o.Get("Exception")
	exception, _ := value.(*PSObject)
	message, _ := exception.Get("Message")
	text, ok := message.(string)
	return text, ok
}

// MemberSet is a named group of extended properties within a PSObject's Members.
type MemberSet map[string]any

// TypedList represents a list with specific TypeNames (for List<PSObject> etc.)
type TypedList struct {
	TypeNames []string
	Items     []interface{}
}

// PSObjectWithRef wraps a PSObject with reference tracking.
type PSObjectWithRef struct {
	PSObject
	RefID int
}

// PSRPEnum represents a .NET enum backed by an Int32.
type PSRPEnum struct {
	Type     string
	Value    int32
	ToString string
}
