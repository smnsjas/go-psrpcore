package serialization

import (
	"encoding/xml"
	"fmt"
	"reflect"
)

// serializeArray serializes a slice or array as a LST element
func (s *Serializer) serializeArray(v reflect.Value, name *string) error {
	// Allocate RefID (arrays are reference types)
	refID := s.refCounter
	s.refCounter++

	s.startObject(refID, name)

	if err := s.writeTypeNames([]string{"System.Object[]", "System.Array", typeNameObject}); err != nil {
		return err
	}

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
	if ref, ok := s.listRefs[list]; ok {
		s.writeObjRef(ref, name)
		return nil
	}
	if s.listRefs == nil {
		s.listRefs = make(map[*TypedList]int)
	}
	refID := s.refCounter
	s.refCounter++
	s.listRefs[list] = refID

	s.startObject(refID, name)

	if err := s.writeTypeNames(list.TypeNames); err != nil {
		return err
	}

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
