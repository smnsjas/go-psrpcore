// Package serialization implements CLIXML serialization and deserialization.
//
// CLIXML is an XML-based format used by PowerShell to serialize objects for
// transmission over PSRP. This package provides encoding and decoding of
// PowerShell objects to and from CLIXML format.
//
// # Supported Types
//
// The following PowerShell types are supported:
//
//   - Primitives: String, Int32, Int64, Boolean, Double, Decimal, DateTime, etc.
//   - Collections: Array (LST), Hashtable (DCT), Queue, Stack
//   - Complex: PSObject with properties and type names
//   - Special: SecureString, PSCredential, ErrorRecord, ScriptBlock
//
// # CLIXML Structure
//
// CLIXML documents have the following root structure:
//
//	<Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04">
//	  <!-- Serialized objects here -->
//	</Objs>
//
// # Type Tags
//
// Common type tags:
//
//	<S>     - String
//	<I32>   - Int32
//	<I64>   - Int64
//	<B>     - Boolean
//	<D>     - Decimal
//	<Db>    - Double
//	<DT>    - DateTime
//	<BA>    - Byte Array (base64)
//	<G>     - GUID
//	<URI>   - URI
//	<Nil>   - Null
//	<Obj>   - Complex object
//	<LST>   - List/Array
//	<DCT>   - Dictionary
//	<SS>    - SecureString
//
// # Reference
//
// MS-PSRP Section 2.2.5: https://docs.microsoft.com/en-us/openspecs/windows_protocols/ms-psrp/
package serialization

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/objects"
)

// PSRPEnum represents a .NET Enum for serialization.
// It allows serializing an Enum as a complex object with TypeNames, String representation, and Integer value.
type PSRPEnum struct {
	Type     string
	Value    int32
	ToString string
}

// CLIXML namespace and version.
const (
	CLIXMLNamespace = "http://schemas.microsoft.com/powershell/2004/04"
	CLIXMLVersion   = "1.1.0.1"
)

// Common CLIXML type names
const (
	typeNameHashtable      = "System.Collections.Hashtable"
	typeNameObject         = "System.Object"
	typeNameProgressRecord = "System.Management.Automation.ProgressRecord"
)

// CLIXML element and attribute names
const (
	elemLST         = "LST" // List/Array element
	elemDCT         = "DCT" // Dictionary element
	elemEnumerable  = "IE"
	elemQueue       = "QUE"
	elemStack       = "STK"
	elemMemberSet   = "MS"
	elemProperties  = "Props"
	elemUInt32      = "U32"
	elemUInt64      = "U64"
	elemVersion     = "Version"
	elemScriptBlock = "SBK"
	elemURI         = "URI"
	elemXMLDocument = "XD"
	elemTypeNameRef = "TNRef"
	attrRefID       = "RefId" // Reference ID attribute
)

// safeInt32 safely converts an int to int32, capping at bounds to prevent overflow.
func safeInt32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

var (
	// ErrUnsupportedType is returned for unsupported types.
	ErrUnsupportedType = errors.New("unsupported type")
	// ErrInvalidCLIXML is returned for malformed CLIXML.
	ErrInvalidCLIXML = errors.New("invalid CLIXML")
	// ErrMaxRecursionDepth is returned when recursion depth limit is exceeded.
	ErrMaxRecursionDepth = errors.New("maximum recursion depth exceeded")
)

// PSObject represents a PowerShell object with type information and properties.
type PSObject struct {
	TypeNames         []string
	Properties        map[string]interface{} // Adapted properties (Props)
	Members           map[string]interface{} // Extended properties (MS)
	OrderedMemberKeys []string               // Optional member serialization order
	ToString          string
	Value             interface{} // Wrapped primitive, object, or collection

	encodeErr     error
	collectionTag string
	hasValue      bool // The wire object can explicitly wrap Nil.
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

// EncryptionProvider defines the interface for encrypting and decrypting sensitive data.
type EncryptionProvider interface {
	Encrypt(data []byte) ([]byte, error)
	Decrypt(data []byte) ([]byte, error)
}

// String returns the string representation of the PSObject.
// It prioritizes the ToString field, then the Value (if present),
// and finally attempts to extract Exception messages if it looks like an ErrorRecord.
func (o *PSObject) String() string {
	var seen map[*PSObject]bool
	for o != nil {
		if o.ToString != "" {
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

// Serializer encodes Go values to CLIXML.
type Serializer struct {
	buf        bytes.Buffer
	refCounter int
	depth      int
	objRefs    map[*PSObject]int // Track PSObject pointer references to avoid cycles (O(1) lookup)
	tnRefs     map[string]int    // Track type name references
	encryptor  EncryptionProvider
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

// pool for deserializers
var deserializerPool = sync.Pool{
	New: func() interface{} {
		return &Deserializer{
			objRefs: make(map[string]objectReference),
			tnRefs:  make(map[string][]string),
		}
	},
}

// pool for property key slices to reduce allocations during sorting
var keySlicePool = sync.Pool{
	New: func() interface{} {
		s := make([]string, 0, 16)
		return &s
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
	clear(s.objRefs)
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
// The type switch is the idiomatic Go pattern for multi-type dispatch and cannot
// be meaningfully reduced without sacrificing clarity.
//
//nolint:gocyclo // Type switch for value serialization - inherent complexity
func (s *Serializer) serializeValueWithName(v interface{}, name *string) error {
	if name != nil && !utf8.ValidString(*name) {
		return fmt.Errorf("%w: property name is not valid UTF-8", ErrInvalidCLIXML)
	}
	rv := reflect.ValueOf(v)
	if v == nil || rv.Kind() == reflect.Pointer && rv.IsNil() {
		s.buf.WriteString("<Nil")
		s.writeNameAttr(name)
		s.buf.WriteString("/>")
		return nil
	}
	if s.depth >= DefaultMaxRecursionDepth {
		return fmt.Errorf("%w: depth %d", ErrMaxRecursionDepth, s.depth)
	}
	s.depth++
	defer func() { s.depth-- }()

	// Check for reference (only for PSObject pointers)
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
		return s.serializePSObject(ErrorRecordToPSObject(&val), name)

	case *objects.ErrorRecord:
		return s.serializePSObject(ErrorRecordToPSObject(val), name)

	case objects.ProgressRecord:
		return s.serializePSObject(ProgressRecordToPSObject(&val), name)

	case *objects.ProgressRecord:
		return s.serializePSObject(ProgressRecordToPSObject(val), name)

	case *objects.SecureString:
		return s.serializeSecureStringFast(val, name)

	case *objects.PSCredential:
		return s.serializeCredential(val, name)

	case objects.ScriptBlock:
		return s.writeStringElement(elemScriptBlock, name, val.Text)

	case *objects.ScriptBlock:
		return s.writeStringElement(elemScriptBlock, name, val.Text)

	case *objects.PowerShell:
		return s.serializePSObject(PowerShellToPSObject(val), name)

	case *objects.Command:
		return s.serializePSObject(CommandToPSObject(val), name)

	case *objects.CommandParameter:
		return s.serializePSObject(CommandParameterToPSObject(val), name)

	case VersionString:
		return s.writeStringElement(elemVersion, name, string(val))

	case objects.Version:
		return s.serializeVersionFast(val, name)

	case *objects.Version:
		return s.serializeVersionFast(*val, name)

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

// Helper methods for Fast Paths

// writeNameAttr writes an optional CLIXML property name as an XML attribute.
func (s *Serializer) writeNameAttr(name *string) {
	if name != nil {
		s.buf.WriteString(` N="`)
		s.writeText(*name)
		s.buf.WriteByte('"')
	}
}

// bytes.Buffer writes cannot fail.
func (s *Serializer) writeText(text string) {
	encoded := encodeCLIXMLString(text)
	if needsXMLEscape(encoded) {
		_ = xml.EscapeText(&s.buf, []byte(encoded))
	} else {
		s.buf.WriteString(encoded)
	}
}

func (s *Serializer) startObject(refID int, name *string) {
	s.buf.WriteString("<Obj")
	s.writeNameAttr(name)
	s.buf.WriteString(` RefId="`)
	s.buf.WriteString(strconv.Itoa(refID))
	s.buf.WriteString(`">`)
}

func (s *Serializer) writeTypeNames(typeNames []string) {
	if len(typeNames) == 0 {
		return
	}
	// CLIXML encoding escapes embedded NULs, making the separator unambiguous.
	var key strings.Builder
	for _, name := range typeNames {
		key.WriteString(encodeCLIXMLString(name))
		key.WriteByte(0)
	}
	if ref, exists := s.tnRefs[key.String()]; exists {
		s.buf.WriteString(`<TNRef RefId="`)
		s.buf.WriteString(strconv.Itoa(ref))
		s.buf.WriteString(`"/>`)
		return
	}
	ref := len(s.tnRefs)
	s.tnRefs[key.String()] = ref
	s.buf.WriteString(`<TN RefId="`)
	s.buf.WriteString(strconv.Itoa(ref))
	s.buf.WriteString(`">`)
	for _, name := range typeNames {
		s.startElement("T", nil)
		s.writeText(name)
		s.endElement("T")
	}
	s.endElement("TN")
}

func (s *Serializer) startElement(tag string, name *string) {
	s.buf.WriteByte('<')
	s.buf.WriteString(tag)
	s.writeNameAttr(name)
	s.buf.WriteByte('>')
}

func (s *Serializer) endElement(tag string) {
	s.buf.WriteString("</")
	s.buf.WriteString(tag)
	s.buf.WriteByte('>')
}

func (s *Serializer) writePrimitive(tag string, name *string, content string) error {
	s.startElement(tag, name)
	s.buf.WriteString(content)
	s.endElement(tag)
	return nil
}

func (s *Serializer) writeStringElement(tag string, name *string, content string) error {
	if !utf8.ValidString(content) {
		return fmt.Errorf("%w: <%s> text is not valid UTF-8", ErrInvalidCLIXML, tag)
	}
	s.startElement(tag, name)
	s.writeText(content)
	s.endElement(tag)
	return nil
}

func (s *Serializer) writeObjRef(refID int, name *string) {
	s.buf.WriteString("<Ref")
	s.writeNameAttr(name)
	s.buf.WriteString(` RefId="`)
	s.buf.WriteString(strconv.Itoa(refID))
	s.buf.WriteString(`"/>`)
}

func (s *Serializer) serializeStringFast(val string, name *string) error {
	return s.writeStringElement("S", name, val)
}

// needsXMLEscape returns true if the string contains characters that need XML escaping.
func needsXMLEscape(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '>', '&', '\'', '"':
			return true
		}
	}
	return false
}

func (s *Serializer) serializeBoolFast(val bool, name *string) error {
	return s.writePrimitive("B", name, strconv.FormatBool(val))
}

func (s *Serializer) serializeByteArrayFast(val []byte, name *string) error {
	s.startElement("BA", name)
	encoder := base64.NewEncoder(base64.StdEncoding, &s.buf)
	if _, err := encoder.Write(val); err != nil {
		return fmt.Errorf("encode byte array: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return fmt.Errorf("close byte array encoding: %w", err)
	}
	s.endElement("BA")
	return nil
}

func (s *Serializer) serializeUUIDFast(val uuid.UUID, name *string) error {
	return s.writePrimitive("G", name, val.String())
}

func (s *Serializer) serializeVersionFast(val objects.Version, name *string) error {
	return s.writePrimitive(elemVersion, name, val.String())
}

func (s *Serializer) serializePSRPEnumFast(val *PSRPEnum, name *string) error {
	refID := s.refCounter
	s.refCounter++

	s.startObject(refID, name)

	s.writeTypeNames([]string{val.Type, "System.Enum", "System.ValueType", typeNameObject})

	s.buf.WriteString("<ToString>")
	encoded := encodeCLIXMLString(val.ToString)
	if err := xml.EscapeText(&s.buf, []byte(encoded)); err != nil {
		return fmt.Errorf("escape enum tostring: %w", err)
	}
	s.buf.WriteString("</ToString>")

	s.buf.WriteString("<I32>")
	s.buf.WriteString(strconv.Itoa(int(val.Value)))
	s.buf.WriteString("</I32>")

	s.buf.WriteString("</Obj>")
	return nil
}

// serializeArray serializes a slice or array as a LST element
func (s *Serializer) serializeArray(v reflect.Value, name *string) error {
	// Allocate RefID (arrays are reference types)
	refID := s.refCounter
	s.refCounter++

	s.startObject(refID, name)

	s.writeTypeNames([]string{"System.Object[]", "System.Array", typeNameObject})

	s.buf.WriteString("<LST>")

	for i := 0; i < v.Len(); i++ {
		val := v.Index(i).Interface()
		if err := s.serializeValueWithName(val, nil); err != nil {
			return fmt.Errorf("serialize array element %d: %w", i, err)
		}
	}

	s.buf.WriteString("</LST>")
	s.buf.WriteString("</Obj>")
	return nil
}

// serializeTypedList serializes a TypedList with custom TypeNames
func (s *Serializer) serializeTypedList(list *TypedList, name *string) error {
	// Allocate RefID
	refID := s.refCounter
	s.refCounter++

	s.startObject(refID, name)

	s.writeTypeNames(list.TypeNames)

	s.buf.WriteString("<LST>")
	for i, item := range list.Items {
		if err := s.serializeValueWithName(item, nil); err != nil {
			return fmt.Errorf("serialize typed list element %d: %w", i, err)
		}
	}
	s.buf.WriteString("</LST>")
	s.buf.WriteString("</Obj>")
	return nil
}

// ErrorRecordToPSObject converts an ErrorRecord to a PSObject for serialization
func ErrorRecordToPSObject(err *objects.ErrorRecord) *PSObject {
	props := make(map[string]interface{})

	// Exception
	if err.Exception.Type != "" || err.Exception.Message != "" {
		exProps := make(map[string]interface{})
		if err.Exception.Type != "" {
			exProps["Type"] = err.Exception.Type
		}
		if err.Exception.Message != "" {
			exProps["Message"] = err.Exception.Message
		}
		if err.Exception.StackTrace != "" {
			exProps["StackTrace"] = err.Exception.StackTrace
		}
		props["Exception"] = &PSObject{
			TypeNames:  []string{"System.Management.Automation.RuntimeException"},
			Properties: exProps,
		}
	}

	// TargetObject
	if err.TargetObject != nil {
		props["TargetObject"] = err.TargetObject
	}

	// FullyQualifiedErrorId
	if err.FullyQualifiedErrorID != "" {
		props["FullyQualifiedErrorId"] = err.FullyQualifiedErrorID
	}

	if err.InvocationInfo != nil {
		props["InvocationInfo"] = invocationInfoToPSObject(err.InvocationInfo)
	}

	// CategoryInfo
	catProps := make(map[string]interface{})
	cat := int(err.CategoryInfo.Category)
	if cat < math.MinInt32 || cat > math.MaxInt32 {
		cat = int(objects.ErrorCategoryNotSpecified)
	}
	catProps["Category"] = int32(cat) // #nosec G115 -- bounds checked above
	if err.CategoryInfo.Activity != "" {
		catProps["Activity"] = err.CategoryInfo.Activity
	}
	if err.CategoryInfo.Reason != "" {
		catProps["Reason"] = err.CategoryInfo.Reason
	}
	props["CategoryInfo"] = &PSObject{
		TypeNames:  []string{"System.Management.Automation.ErrorCategoryInfo"},
		Properties: catProps,
	}

	return &PSObject{
		TypeNames:  []string{"System.Management.Automation.ErrorRecord", typeNameObject},
		Properties: props,
		ToString:   err.Exception.Message,
	}
}

func invocationInfoToPSObject(info *objects.InvocationInfo) *PSObject {
	props := make(map[string]any)
	if info.MyCommand != "" {
		props["MyCommand"] = info.MyCommand
	}
	if info.ScriptLineNumber > 0 {
		props["ScriptLineNumber"] = safeInt32(info.ScriptLineNumber)
	}
	if info.ScriptName != "" {
		props["ScriptName"] = info.ScriptName
	}
	return &PSObject{
		TypeNames:  []string{"System.Management.Automation.InvocationInfo"},
		Properties: props,
	}
}

// ProgressRecordToPSObject converts a ProgressRecord to a PSObject for serialization.
func ProgressRecordToPSObject(record *objects.ProgressRecord) *PSObject {
	props := make(map[string]interface{})

	props["ActivityId"] = safeInt32(record.ActivityID)
	props["ParentActivityId"] = safeInt32(record.ParentActivityID)
	props["Activity"] = record.Activity
	props["StatusDescription"] = record.StatusDescription
	props[progressCurrentOperation] = record.CurrentOperation
	props["PercentComplete"] = safeInt32(record.PercentComplete)
	props["SecondsRemaining"] = safeInt32(record.SecondsRemaining)
	props["RecordType"] = safeInt32(int(record.RecordType))

	return &PSObject{
		TypeNames: []string{
			typeNameProgressRecord,
			typeNameObject,
		},
		Properties: props,
	}
}

// serializePSObject serializes a PSObject with TypeNames and Properties
func (s *Serializer) serializePSObject(obj *PSObject, name *string) error {
	if obj.encodeErr != nil {
		return obj.encodeErr
	}
	// Allocate RefID for this object
	refID := s.refCounter
	s.refCounter++
	s.addObjRef(obj, refID)

	s.startObject(refID, name)

	s.writeTypeNames(obj.TypeNames)

	if obj.ToString != "" {
		if err := s.writeStringElement("ToString", nil, obj.ToString); err != nil {
			return err
		}
	}

	// Write the optional wrapped value or collection before the properties.
	if obj.collectionTag != "" {
		if err := s.serializeCollection(obj.collectionTag, obj.Value); err != nil {
			return err
		}
	} else if obj.hasValue || obj.Value != nil {
		if err := s.serializeValue(obj.Value); err != nil {
			return fmt.Errorf("serialize wrapped value: %w", err)
		}
	}

	if len(obj.Properties) > 0 {
		if err := s.serializeProperties(elemProperties, nil, obj.Properties, nil); err != nil {
			return err
		}
	}
	if len(obj.Members) > 0 {
		if err := s.serializeProperties(elemMemberSet, nil, obj.Members, obj.OrderedMemberKeys); err != nil {
			return err
		}
	}
	s.endElement("Obj")
	return nil
}

func (s *Serializer) serializeProperties(tag string, name *string, props map[string]any, order []string) error {
	s.startElement(tag, name)
	seen := make(map[string]bool, len(order))
	for _, key := range order {
		val, exists := props[key]
		if !exists || seen[key] {
			continue
		}
		if err := s.serializeProperty(key, val); err != nil {
			return err
		}
		seen[key] = true
	}
	keys := keySlicePool.Get().(*[]string)
	for key := range props {
		if !seen[key] {
			*keys = append(*keys, key)
		}
	}
	defer releaseKeys(keys)
	sort.Strings(*keys)
	for _, key := range *keys {
		if err := s.serializeProperty(key, props[key]); err != nil {
			return err
		}
	}
	s.endElement(tag)
	return nil
}

func (s *Serializer) serializeProperty(name string, val any) error {
	if err := s.serializeValueWithName(val, &name); err != nil {
		return fmt.Errorf("serialize property %q: %w", name, err)
	}
	return nil
}

func releaseKeys(keys *[]string) {
	clear(*keys)
	*keys = (*keys)[:0]
	keySlicePool.Put(keys)
}

// Deserializer decodes CLIXML to Go values.
type Deserializer struct {
	dec           *xml.Decoder
	objRefs       map[string]objectReference // Track deserialized objects by RefId
	tnRefs        map[string][]string        // Track TypeNames by RefId
	depth         int                        // Current recursion depth
	maxDepth      int                        // Maximum allowed recursion depth
	decryptor     EncryptionProvider
	preserveTypes bool
}

const (
	// DefaultMaxRecursionDepth is the default limit for CLIXML nesting depth
	DefaultMaxRecursionDepth = 100
)

// NewDeserializer creates a new Deserializer with default recursion limit.
func NewDeserializer() *Deserializer {
	return NewDeserializerWithEncryption(nil)
}

// NewDeserializerWithEncryption creates a new Deserializer with an encryption provider.
func NewDeserializerWithEncryption(decryptor EncryptionProvider) *Deserializer {
	return NewDeserializerWithMaxDepthAndEncryption(DefaultMaxRecursionDepth, decryptor)
}

// NewDeserializerWithMaxDepth creates a new Deserializer with custom recursion limit.
func NewDeserializerWithMaxDepth(maxDepth int) *Deserializer {
	return NewDeserializerWithMaxDepthAndEncryption(maxDepth, nil)
}

// NewDeserializerWithMaxDepthAndEncryption creates a new Deserializer with custom settings.
func NewDeserializerWithMaxDepthAndEncryption(maxDepth int, decryptor EncryptionProvider) *Deserializer {
	d := deserializerPool.Get().(*Deserializer)
	d.Reset()
	d.maxDepth = maxDepth
	d.decryptor = decryptor
	return d
}

// Close returns the Deserializer to the pool.
func (d *Deserializer) Close() {
	if d == nil {
		return
	}
	d.Reset()
	d.maxDepth = 0
	d.decryptor = nil
	d.preserveTypes = false
	deserializerPool.Put(d)
}

// SetPreserveTypes controls decoding of Version values and wrapped collections.
// When enabled, Version values decode as VersionString and collection wrappers
// remain PSObjects, retaining their type names and reference identity. By
// default Version values decode as strings and plain wrappers may be unwrapped.
func (d *Deserializer) SetPreserveTypes(preserve bool) {
	d.preserveTypes = preserve
}

// Reset clears document state and preserves the decoder settings.
func (d *Deserializer) Reset() {
	d.dec = nil
	clear(d.objRefs)
	clear(d.tnRefs)
	d.depth = 0
}

// Deserialize reads a wrapped CLIXML document or a sequence of raw values.
// References are scoped to this call and shared by its values.
func (d *Deserializer) Deserialize(data []byte) ([]interface{}, error) {
	d.Reset()
	defer d.Reset()
	d.dec = xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))

	first, err := d.nextSignificantToken()
	if err != nil {
		return nil, fmt.Errorf("%w: read first element: %w", ErrInvalidCLIXML, err)
	}
	se, ok := first.(xml.StartElement)
	if !ok {
		return nil, fmt.Errorf("%w: expected root element", ErrInvalidCLIXML)
	}
	if se.Name.Local == "Objs" {
		results, err := d.deserializeList(se.Name.Local)
		if err != nil {
			return nil, err
		}
		if _, err := d.nextSignificantToken(); err != io.EOF {
			return nil, fmt.Errorf("%w: trailing data after Objs", ErrInvalidCLIXML)
		}
		return results, nil
	}
	var results []interface{}
	for {
		val, err := d.deserializeElement(se)
		if err != nil {
			return nil, err
		}
		results = append(results, val)
		tok, err := d.nextSignificantToken()
		if err == io.EOF {
			return results, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: read next root: %w", ErrInvalidCLIXML, err)
		}
		se, ok = tok.(xml.StartElement)
		if !ok {
			return nil, fmt.Errorf("%w: expected another raw root", ErrInvalidCLIXML)
		}
	}
}

func (d *Deserializer) nextSignificantToken() (xml.Token, error) {
	for {
		tok, err := d.dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.Comment, xml.Directive, xml.ProcInst:
			continue
		case xml.CharData:
			if len(bytes.TrimSpace(t)) == 0 {
				continue
			}
			return nil, fmt.Errorf("%w: unexpected text", ErrInvalidCLIXML)
		default:
			return tok, nil
		}
	}
}

func (d *Deserializer) deserializeElement(se xml.StartElement) (interface{}, error) {
	if d.depth >= d.maxDepth {
		return nil, fmt.Errorf("%w: depth %d", ErrMaxRecursionDepth, d.maxDepth)
	}
	d.depth++
	defer func() { d.depth-- }()

	switch se.Name.Local {
	case "Nil":
		if err := d.dec.Skip(); err != nil {
			return nil, fmt.Errorf("skip nil: %w", err)
		}
		return nil, nil
	case elemLST, elemEnumerable, elemQueue, elemStack:
		return d.deserializeList(se.Name.Local)
	case elemDCT:
		entries, err := d.deserializeDict()
		if err != nil {
			return nil, err
		}
		return plainDictionary(entries), nil
	case "Obj":
		return d.deserializeObject(se)
	case "Ref":
		return d.deserializeRef(se)
	case "SS":
		return d.deserializeSecureString(se)
	default:
		return d.deserializePrimitive(se)
	}
}

func (d *Deserializer) deserializeList(tag string) ([]interface{}, error) {
	// Pre-allocate with typical list size to reduce reallocations
	result := make([]interface{}, 0, 8)

	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			val, err := d.deserializeElement(t)
			if err != nil {
				return nil, err
			}
			result = append(result, val)

		case xml.EndElement:
			if t.Name.Local == tag {
				return result, nil
			}
		}
	}
}
