package serialization

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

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

func (s *Serializer) writeTypeNames(typeNames []string) error {
	if len(typeNames) == 0 {
		return nil
	}
	// CLIXML encoding escapes embedded NULs, making the separator unambiguous.
	var key strings.Builder
	for _, name := range typeNames {
		if !utf8.ValidString(name) {
			return fmt.Errorf("%w: type name is not valid UTF-8", ErrInvalidCLIXML)
		}
		key.WriteString(encodeCLIXMLString(name))
		key.WriteByte(0)
	}
	if ref, exists := s.tnRefs[key.String()]; exists {
		s.buf.WriteString(`<TNRef RefId="`)
		s.buf.WriteString(strconv.Itoa(ref))
		s.buf.WriteString(`"/>`)
		return nil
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
	return nil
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

func (s *Serializer) serializeVersion(text string, name *string) error {
	if err := validateVersion(text); err != nil {
		return err
	}
	return s.writeStringElement(elemVersion, name, text)
}
