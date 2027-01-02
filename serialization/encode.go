package serialization

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/objects"
)

// Serializer encodes Go values to CLIXML.
type Serializer struct {
	buf        bytes.Buffer
	refCounter int
	depth      int
	objRefs    map[*PSObject]int // Track PSObject pointer references to avoid cycles (O(1) lookup)
	listRefs   map[*TypedList]int
	tnRefs     map[string]int // Track type name references
	encryptor  EncryptionProvider
	rawPayload bool // A single PSRP payload, without an Objs wrapper.
}

// pool for serializers
var serializerPool = sync.Pool{
	New: func() interface{} {
		return &Serializer{
			objRefs: make(map[*PSObject]int, 64),
			tnRefs:  make(map[string]int),
		}
	},
}

// NewSerializer creates a new Serializer.
// It retrieves a serializer from the pool. Release it with Close().
func NewSerializer() *Serializer {
	return NewSerializerWithEncryption(nil)
}

// NewSerializerWithEncryption creates a new Serializer with an encryption provider.
func NewSerializerWithEncryption(encryptor EncryptionProvider) *Serializer {
	s := serializerPool.Get().(*Serializer)
	s.Reset()
	s.encryptor = encryptor
	return s
}

// Close returns the Serializer to the pool.
func (s *Serializer) Close() {
	if s == nil {
		return
	}
	s.Reset()
	s.encryptor = nil
	serializerPool.Put(s)
}

// Reset clears document state while preserving the encryption provider.
func (s *Serializer) Reset() {
	s.buf.Reset()
	s.refCounter = 0
	s.depth = 0
	s.rawPayload = false
	clear(s.objRefs)
	clear(s.listRefs)
	clear(s.tnRefs)
}

// findObjRef searches for an existing object reference
func (s *Serializer) findObjRef(v interface{}) (int, bool) {
	// Only track PSObject pointers for reference detection
	if pObj, ok := v.(*PSObject); ok {
		if refID, exists := s.objRefs[pObj]; exists {
			return refID, true
		}
	}
	return 0, false
}

// addObjRef adds a new object reference
func (s *Serializer) addObjRef(v interface{}, refID int) {
	// Only track PSObject pointers
	if pObj, ok := v.(*PSObject); ok {
		s.objRefs[pObj] = refID
	}
}

// Serialize converts a Go value to CLIXML bytes.
func (s *Serializer) Serialize(v interface{}) ([]byte, error) {
	s.Reset()

	// Omit XML header for PSRP payloads as they are usually fragments or wrapped
	// s.buf.WriteString(xml.Header)

	// Write root Objs element
	s.buf.WriteString(`<Objs Version="` + CLIXMLVersion + `" xmlns="` + CLIXMLNamespace + `">`)

	if err := s.serializeValue(v); err != nil {
		return nil, fmt.Errorf("serialize value: %w", err)
	}

	s.buf.WriteString("</Objs>")

	// Return a copy of the data to ensure safety when the serializer is returned to the pool
	// The pool reuse clears the buffer, which would invalidate the slice if we returned it directly
	/// guarding against async usage of the returned slice.
	// We use append which allocates a new slice of the exact required size.
	return append([]byte(nil), s.buf.Bytes()...), nil
}

// SerializeUnsafe converts a Go value to CLIXML bytes WITHOUT allocating a copy.
//
// WARNING: The returned slice is valid ONLY until the next call to Serialize/Reset/Close
// on this Serializer. The caller must NOT retain the slice or modify it.
// This is intended for zero-allocation scenarios where the data is immediately consumed
// (e.g., written to a network socket or copied to another buffer).
func (s *Serializer) SerializeUnsafe(v interface{}) ([]byte, error) {
	s.Reset()

	// Write root Objs element
	s.buf.WriteString(`<Objs Version="` + CLIXMLVersion + `" xmlns="` + CLIXMLNamespace + `">`)

	if err := s.serializeValue(v); err != nil {
		return nil, fmt.Errorf("serialize value: %w", err)
	}

	s.buf.WriteString("</Objs>")

	return s.buf.Bytes(), nil
}

// SerializeRaw converts a Go value to CLIXML bytes WITHOUT the <Objs> wrapper.
// This is used for PSRP message payloads which expect raw serialized objects.
// Per MS-PSRP, message data contains serialized objects directly, not wrapped in <Objs>.
func (s *Serializer) SerializeRaw(v interface{}) ([]byte, error) {
	s.Reset()
	s.rawPayload = true

	if err := s.serializeValue(v); err != nil {
		return nil, fmt.Errorf("serialize value: %w", err)
	}

	return append([]byte(nil), s.buf.Bytes()...), nil
}

// SerializeRawUnsafe converts a Go value to CLIXML bytes WITHOUT the <Objs> wrapper and WITHOUT allocating a copy.
//
// WARNING: The returned slice is valid ONLY until the next call to Serialize/Reset/Close
// on this Serializer. The caller must NOT retain the slice or modify it.
func (s *Serializer) SerializeRawUnsafe(v interface{}) ([]byte, error) {
	s.Reset()
	s.rawPayload = true

	if err := s.serializeValue(v); err != nil {
		return nil, fmt.Errorf("serialize value: %w", err)
	}

	return s.buf.Bytes(), nil
}

// SerializeMultipleRaw serializes multiple values WITHOUT the <Objs> wrapper.
// This is used for PSRP messages that contain multiple sequential objects.
func (s *Serializer) SerializeMultipleRaw(values ...interface{}) ([]byte, error) {
	s.Reset()

	for _, v := range values {
		if err := s.serializeValue(v); err != nil {
			return nil, fmt.Errorf("serialize value: %w", err)
		}
	}

	return append([]byte(nil), s.buf.Bytes()...), nil
}

func (s *Serializer) serializeValue(v interface{}) error {
	return s.serializeValueWithName(v, nil)
}

// serializeValueWithName handles serialization dispatch for all supported types.

//nolint:gocyclo // Type switch for value serialization - inherent complexity
func (s *Serializer) serializeValueWithName(v interface{}, name *string) error {
	if name != nil && !utf8.ValidString(*name) {
		return fmt.Errorf("%w: property name is not valid UTF-8", ErrInvalidCLIXML)
	}
	if s.depth >= DefaultMaxRecursionDepth {
		return fmt.Errorf("%w: depth %d", ErrMaxRecursionDepth, s.depth)
	}
	rv := reflect.ValueOf(v)
	if v == nil || rv.Kind() == reflect.Pointer && rv.IsNil() {
		s.buf.WriteString("<Nil")
		s.writeNameAttr(name)
		s.buf.WriteString("/>")
		return nil
	}
	s.depth++
	defer func() { s.depth-- }()

	// Typed lists check their own references in serializeTypedList.
	switch v.(type) {
	case *PSObject:
		if refID, exists := s.findObjRef(v); exists {
			s.writeObjRef(refID, name)
			return nil
		}
	}

	switch val := v.(type) {
	case *PSRPEnum:
		return s.serializePSRPEnumFast(val, name)

	case string:
		return s.serializeStringFast(val, name)

	case int:
		if val >= math.MinInt32 && val <= math.MaxInt32 {
			return s.writePrimitive("I32", name, strconv.Itoa(val))
		}
		return s.writePrimitive("I64", name, strconv.Itoa(val))

	case int8:
		return s.writePrimitive("SB", name, strconv.FormatInt(int64(val), 10))

	case int16:
		return s.writePrimitive("I16", name, strconv.FormatInt(int64(val), 10))

	case int32:
		return s.writePrimitive("I32", name, strconv.FormatInt(int64(val), 10))

	case int64:
		return s.writePrimitive("I64", name, strconv.FormatInt(val, 10))

	case uint:
		tag := elemUInt32
		if uint64(val) > math.MaxUint32 {
			tag = elemUInt64
		}
		return s.writePrimitive(tag, name, strconv.FormatUint(uint64(val), 10))

	case uint8:
		return s.writePrimitive("By", name, strconv.FormatUint(uint64(val), 10))

	case uint16:
		return s.writePrimitive("U16", name, strconv.FormatUint(uint64(val), 10))

	case uint32:
		return s.writePrimitive(elemUInt32, name, strconv.FormatUint(uint64(val), 10))

	case uint64:
		return s.writePrimitive(elemUInt64, name, strconv.FormatUint(val, 10))

	case Char:
		return s.writePrimitive("C", name, strconv.FormatUint(uint64(val), 10))

	case Decimal:
		if err := validateDecimal(string(val)); err != nil {
			return err
		}
		return s.writePrimitive("D", name, string(val))

	case TimeSpan:
		return s.writePrimitive("TS", name, val.String())

	case time.Duration:
		if val%timeSpanTick != 0 {
			return fmt.Errorf("TimeSpan cannot represent sub-tick duration %v", val)
		}
		return s.writePrimitive("TS", name, TimeSpan(val/timeSpanTick).String())

	case URI:
		return s.writeStringElement(elemURI, name, string(val))

	case XMLDocument:
		return s.writeStringElement(elemXMLDocument, name, string(val))

	case bool:
		return s.serializeBoolFast(val, name)

	case float32:
		return s.writePrimitive("Sg", name, formatFloat(float64(val), 32))

	case float64:
		return s.writePrimitive("Db", name, formatFloat(val, 64))

	case []byte:
		return s.serializeByteArrayFast(val, name)

	case time.Time:
		return s.serializeDateTime(val, name, false)

	case UnspecifiedDateTime:
		return s.serializeDateTime(val.Time, name, true)

	case uuid.UUID:
		return s.serializeUUIDFast(val, name)

	case []interface{}:
		return s.serializeArray(reflect.ValueOf(val), name)

	case PSObject:
		return s.serializePSObject(&val, name)

	case *PSObject:
		return s.serializePSObject(val, name)

	case map[string]interface{}:
		return s.serializeHashtable(val, name)

	case map[interface{}]interface{}:
		return s.serializeGenericMap(val, name)

	case Dictionary:
		return s.serializeDictionary(val, name)

	case MemberSet:
		return s.serializeProperties(elemMemberSet, name, val, nil)

	case objects.ErrorRecord:
		return s.serializeErrorRecord(&val, name)

	case *objects.ErrorRecord:
		return s.serializeErrorRecord(val, name)

	case objects.DebugRecord:
		return s.serializeDiagnostic(debugRecordType, val.Message, val.InvocationInfo, name)
	case *objects.DebugRecord:
		return s.serializeDiagnostic(debugRecordType, val.Message, val.InvocationInfo, name)

	case objects.WarningRecord:
		return s.serializeDiagnostic(warningRecordType, val.Message, val.InvocationInfo, name)
	case *objects.WarningRecord:
		return s.serializeDiagnostic(warningRecordType, val.Message, val.InvocationInfo, name)

	case objects.VerboseRecord:
		return s.serializeDiagnostic(verboseRecordType, val.Message, val.InvocationInfo, name)
	case *objects.VerboseRecord:
		return s.serializeDiagnostic(verboseRecordType, val.Message, val.InvocationInfo, name)

	case objects.InformationRecord:
		return s.serializeInformation(&val, name)
	case *objects.InformationRecord:
		return s.serializeInformation(val, name)

	case objects.ProgressRecord:
		return s.serializeProgressRecord(&val, name)

	case *objects.ProgressRecord:
		return s.serializeProgressRecord(val, name)

	case *objects.SecureString:
		return s.serializeSecureStringFast(val, name)

	case *objects.PSCredential:
		return s.serializeCredential(val, name)

	case objects.ScriptBlock:
		return s.writeStringElement(elemScriptBlock, name, val.Text)

	case *objects.ScriptBlock:
		return s.writeStringElement(elemScriptBlock, name, val.Text)

	case objects.Coordinates:
		return s.serializePSObject(remotingProperties(
			remotingProperty{"x", val.X}, remotingProperty{"y", val.Y},
		), name)

	case objects.Size:
		return s.serializePSObject(remotingProperties(
			remotingProperty{"width", val.Width}, remotingProperty{"height", val.Height},
		), name)

	case *objects.PowerShell:
		return s.serializePSObject(PowerShellToPSObject(val), name)

	case *objects.Command:
		return s.serializePSObject(CommandToPSObject(val), name)

	case *objects.CommandParameter:
		return s.serializePSObject(CommandParameterToPSObject(val), name)

	case VersionString:
		return s.serializeVersion(string(val), name)

	case objects.Version:
		return s.serializeVersion(val.String(), name)

	case *objects.Version:
		return s.serializeVersion(val.String(), name)

	case *TypedList:
		return s.serializeTypedList(val, name)

	default:
		// Handle generic slices/arrays
		switch rv.Kind() {
		case reflect.Slice, reflect.Array:
			return s.serializeArray(rv, name)
		}

		return fmt.Errorf("%w: %T", ErrUnsupportedType, v)
	}
}
