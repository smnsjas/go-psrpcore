package serialization

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sync"
)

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

// pool for deserializers
var deserializerPool = sync.Pool{
	New: func() interface{} {
		return &Deserializer{
			objRefs: make(map[string]objectReference),
			tnRefs:  make(map[string][]string),
		}
	},
}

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
