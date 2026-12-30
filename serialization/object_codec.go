package serialization

import (
	"encoding/xml"
	"fmt"
)

type objectReference struct {
	value      any
	inProgress bool
	usedEarly  bool
}

func attribute(se xml.StartElement, name string) (string, bool) {
	for _, attr := range se.Attr {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value, true
		}
	}
	return "", false
}

func propertyName(se xml.StartElement) (string, bool, error) {
	raw, found := attribute(se, "N")
	name, err := decodeCLIXMLString(raw)
	if err != nil {
		return "", found, fmt.Errorf("decode property name: %w", err)
	}
	return name, found, nil
}

func (d *Deserializer) deserializeObject(se xml.StartElement) (any, error) {
	obj := &PSObject{}
	refID, hasRef := attribute(se, attrRefID)
	if hasRef {
		if _, found := d.objRefs[refID]; found {
			return nil, fmt.Errorf("%w: duplicate object RefId %q", ErrInvalidCLIXML, refID)
		}
		d.objRefs[refID] = objectReference{value: obj, inProgress: true}
	}
	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := d.deserializeObjectChild(obj, t); err != nil {
				return nil, err
			}
		case xml.EndElement:
			ref := d.objRefs[refID]
			value := d.finalizeObject(obj, ref.usedEarly)
			if hasRef {
				d.objRefs[refID] = objectReference{value: value}
			}
			return value, nil
		}
	}
}

func (d *Deserializer) finalizeObject(obj *PSObject, usedEarly bool) any {
	// Keep existing native list and hashtable results for plain containers. A
	// referenced placeholder must remain the result if a child already holds it.
	if d.preserveTypes || usedEarly || len(obj.Properties) != 0 || len(obj.Members) != 0 || obj.HasToString() {
		return obj
	}
	switch obj.collectionTag {
	case elemLST, elemEnumerable:
		return obj.Value
	case elemDCT:
		if len(obj.TypeNames) == 0 || obj.TypeNames[0] == typeNameHashtable {
			return plainDictionary(obj.Value.(Dictionary))
		}
	}
	return obj
}

func (d *Deserializer) deserializeObjectChild(obj *PSObject, se xml.StartElement) error {
	tag := se.Name.Local
	switch tag {
	case "TN", elemTypeNameRef:
		if obj.TypeNames != nil {
			return fmt.Errorf("%w: multiple type-name elements", ErrInvalidCLIXML)
		}
		typeNames, err := d.deserializeTypeNames(se)
		obj.TypeNames = typeNames
		return err
	case "ToString":
		if obj.HasToString() {
			return fmt.Errorf("%w: multiple ToString elements", ErrInvalidCLIXML)
		}
		text, err := d.readEscapedString(se)
		obj.ToString = text
		obj.ToStringSet = text == ""
		return err
	case elemProperties, elemMemberSet:
		props := &obj.Properties
		if tag == elemMemberSet {
			props = &obj.Members
		}
		if *props == nil {
			*props = make(map[string]any)
		}
		return d.deserializeProperties(se, *props)
	}

	name, hasName, err := propertyName(se)
	if err != nil {
		return err
	}
	value, err := d.deserializeObjectValue(se, hasName)
	if err != nil {
		return err
	}
	if hasName {
		if obj.Properties == nil {
			obj.Properties = make(map[string]any)
		}
		return addProperty(obj.Properties, name, value)
	}
	if obj.hasValue {
		return fmt.Errorf("%w: object has more than one wrapped value", ErrInvalidCLIXML)
	}
	obj.Value, obj.hasValue = value, true
	switch tag {
	case elemLST, elemDCT, elemEnumerable, elemQueue, elemStack:
		obj.collectionTag = tag
	}
	return nil
}

// A collection body shares its enclosing object's depth. Named children are
// separate values, even when their own contents are collections.
func (d *Deserializer) deserializeObjectValue(se xml.StartElement, named bool) (any, error) {
	if !named {
		switch se.Name.Local {
		case elemLST, elemEnumerable, elemQueue, elemStack:
			return d.deserializeList(se.Name.Local)
		case elemDCT:
			// Keep ordered entries until the object's type and metadata are known.
			return d.deserializeDict()
		}
	}
	return d.deserializeElement(se)
}

func (d *Deserializer) deserializeTypeNames(se xml.StartElement) ([]string, error) {
	refID, hasRef := attribute(se, attrRefID)
	if se.Name.Local == elemTypeNameRef {
		if typeNames, found := d.tnRefs[refID]; hasRef && found {
			return append([]string(nil), typeNames...), d.dec.Skip()
		}
		return nil, fmt.Errorf("%w: unknown TNRef %q", ErrInvalidCLIXML, refID)
	}
	if _, found := d.tnRefs[refID]; hasRef && found {
		return nil, fmt.Errorf("%w: duplicate type-name RefId %q", ErrInvalidCLIXML, refID)
	}
	values := make([]string, 0, 4)
	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "T" {
				return nil, fmt.Errorf("%w: expected a type name, found <%s>", ErrInvalidCLIXML, t.Name.Local)
			}
			name, decodeErr := d.readEscapedString(t)
			if decodeErr != nil {
				return nil, decodeErr
			}
			values = append(values, name)
		case xml.EndElement:
			if hasRef {
				d.tnRefs[refID] = values
			}
			return values, nil
		}
	}
}

func (d *Deserializer) deserializeProperties(se xml.StartElement, props map[string]any) error {
	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name, hasName, nameErr := propertyName(t)
			if nameErr != nil {
				return nameErr
			}
			if !hasName {
				return fmt.Errorf("%w: missing property name on <%s>", ErrInvalidCLIXML, t.Name.Local)
			}
			var value any
			if t.Name.Local == elemMemberSet && se.Name.Local == elemMemberSet {
				if d.depth >= d.maxDepth {
					return fmt.Errorf("%w: depth %d", ErrMaxRecursionDepth, d.maxDepth)
				}
				set := make(MemberSet)
				d.depth++
				err = d.deserializeProperties(t, set)
				d.depth--
				value = set
			} else {
				value, err = d.deserializeElement(t)
			}
			if err != nil {
				return fmt.Errorf("decode property %q: %w", name, err)
			}
			if err := addProperty(props, name, value); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

func addProperty(props map[string]any, name string, value any) error {
	if _, exists := props[name]; exists {
		return fmt.Errorf("%w: duplicate property %q", ErrInvalidCLIXML, name)
	}
	props[name] = value
	return nil
}

func (d *Deserializer) deserializeRef(se xml.StartElement) (any, error) {
	id, hasRef := attribute(se, attrRefID)
	if !hasRef {
		return nil, fmt.Errorf("%w: Ref missing RefId", ErrInvalidCLIXML)
	}
	ref, found := d.objRefs[id]
	if !found {
		return nil, fmt.Errorf("%w: reference to unknown object %q", ErrInvalidCLIXML, id)
	}
	if err := d.dec.Skip(); err != nil {
		return nil, err
	}
	if ref.inProgress {
		ref.usedEarly = true
		d.objRefs[id] = ref
	}
	return ref.value, nil
}
