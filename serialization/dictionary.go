package serialization

import (
	"encoding/xml"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"
)

// DictionaryEntry holds one typed CLIXML dictionary key and its value.
type DictionaryEntry struct {
	Key   any
	Value any
}

// Dictionary preserves the entry order and typed keys of a CLIXML dictionary.
// Plain hashtables with only string keys decode to map[string]any instead.
type Dictionary []DictionaryEntry

const (
	dictKey   = "Key"
	dictValue = "Value"
)

func (s *Serializer) startHashtable(name *string) error {
	s.startObject(s.refCounter, name)
	s.refCounter++
	return s.writeTypeNames([]string{typeNameHashtable, typeNameObject})
}

func (s *Serializer) serializeHashtable(m map[string]any, name *string) error {
	if err := s.startHashtable(name); err != nil {
		return err
	}
	if err := s.serializeStringMapEntries(m); err != nil {
		return err
	}
	s.endElement("Obj")
	return nil
}

func (s *Serializer) serializeGenericMap(m map[any]any, name *string) error {
	entries := make(Dictionary, 0, len(m))
	for key, value := range m {
		entries = append(entries, DictionaryEntry{Key: key, Value: value})
	}
	if len(entries) > 1 {
		keys := make([]string, len(entries))
		for i, entry := range entries {
			keys[i] = fmt.Sprintf("%T:%v", entry.Key, entry.Key)
		}
		sort.Sort(dictionaryOrder{entries, keys})
	}
	return s.serializeDictionary(entries, name)
}

// Keep each formatted sort key with its entry. Equal sort keys need not
// identify the same dictionary key, so they cannot be used for lookup.
type dictionaryOrder struct {
	entries Dictionary
	keys    []string
}

func (d dictionaryOrder) Len() int           { return len(d.entries) }
func (d dictionaryOrder) Less(i, j int) bool { return d.keys[i] < d.keys[j] }
func (d dictionaryOrder) Swap(i, j int) {
	d.entries[i], d.entries[j] = d.entries[j], d.entries[i]
	d.keys[i], d.keys[j] = d.keys[j], d.keys[i]
}

func (s *Serializer) serializeDictionary(entries Dictionary, name *string) error {
	if err := s.startHashtable(name); err != nil {
		return err
	}
	if err := s.serializeDictEntries(entries); err != nil {
		return err
	}
	s.endElement("Obj")
	return nil
}

func (s *Serializer) serializeCollection(tag string, value any) error {
	switch v := value.(type) {
	case []any:
		s.startElement(tag, nil)
		for i, item := range v {
			if err := s.serializeValue(item); err != nil {
				return fmt.Errorf("serialize <%s> item %d: %w", tag, i, err)
			}
		}
		s.endElement(tag)
		return nil
	case map[string]any:
		return s.serializeStringMapEntries(v)
	case Dictionary:
		return s.serializeDictEntries(v)
	default:
		return fmt.Errorf("%w: %T as <%s>", ErrUnsupportedType, value, tag)
	}
}

func (s *Serializer) serializeStringMapEntries(m map[string]any) error {
	keys := keySlicePool.Get().(*[]string)
	defer releaseKeys(keys)
	for key := range m {
		*keys = append(*keys, key)
	}
	sort.Strings(*keys)

	s.startElement(elemDCT, nil)
	for _, key := range *keys {
		if err := s.serializeDictEntry(DictionaryEntry{Key: key, Value: m[key]}); err != nil {
			return err
		}
	}
	s.endElement(elemDCT)
	return nil
}

func (s *Serializer) serializeDictEntries(entries Dictionary) error {
	seen := make(map[any]bool, len(entries))
	s.startElement(elemDCT, nil)
	for _, entry := range entries {
		if err := checkDictionaryKey(seen, entry.Key); err != nil {
			return err
		}
		if err := s.serializeDictEntry(entry); err != nil {
			return err
		}
	}
	s.endElement(elemDCT)
	return nil
}

func (s *Serializer) serializeDictEntry(entry DictionaryEntry) error {
	s.startElement("En", nil)
	if err := s.serializeValueWithName(entry.Key, new(dictKey)); err != nil {
		return fmt.Errorf("serialize dictionary key: %w", err)
	}
	if err := s.serializeValueWithName(entry.Value, new(dictValue)); err != nil {
		return fmt.Errorf("serialize dictionary value: %w", err)
	}
	s.endElement("En")
	return nil
}

func (d *Deserializer) deserializeDict() (Dictionary, error) {
	entries := make(Dictionary, 0, 8)
	seen := make(map[any]bool)
	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "En" {
				return nil, fmt.Errorf("%w: expected dictionary entry, found <%s>", ErrInvalidCLIXML, t.Name.Local)
			}
			entry, err := d.deserializeDictEntry()
			if err != nil {
				return nil, err
			}
			if err := checkDictionaryKey(seen, entry.Key); err != nil {
				return nil, err
			}
			entries = append(entries, entry)
		case xml.EndElement:
			return entries, nil
		}
	}
}

func (d *Deserializer) deserializeDictEntry() (DictionaryEntry, error) {
	var entry DictionaryEntry
	var hasKey, hasValue bool
	for {
		tok, err := d.nextSignificantToken()
		if err != nil {
			return DictionaryEntry{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name, _, nameErr := propertyName(t)
			if nameErr != nil {
				return DictionaryEntry{}, nameErr
			}
			var target *any
			var seen *bool
			switch name {
			case dictKey:
				target, seen = &entry.Key, &hasKey
			case dictValue:
				target, seen = &entry.Value, &hasValue
			default:
				return DictionaryEntry{}, fmt.Errorf("%w: unexpected dictionary entry field %q", ErrInvalidCLIXML, name)
			}
			if *seen {
				return DictionaryEntry{}, fmt.Errorf("%w: duplicate dictionary entry field %q", ErrInvalidCLIXML, name)
			}
			value, decodeErr := d.deserializeDictItem(t, name)
			if decodeErr != nil {
				return DictionaryEntry{}, decodeErr
			}
			*target, *seen = value, true
		case xml.EndElement:
			if !hasKey || !hasValue {
				return DictionaryEntry{}, fmt.Errorf("%w: dictionary entry requires Key and Value", ErrInvalidCLIXML)
			}
			return entry, nil
		}
	}
}

func (d *Deserializer) deserializeDictItem(se xml.StartElement, name string) (any, error) {
	value, err := d.deserializeElement(se)
	if err != nil {
		return nil, err
	}
	// A typed Version key must stay distinct from a string key with the same text.
	if version, ok := value.(string); ok && name == dictKey && se.Name.Local == elemVersion {
		return VersionString(version), nil
	}
	return value, nil
}

func plainDictionary(entries Dictionary) any {
	for _, entry := range entries {
		if _, ok := entry.Key.(string); !ok {
			return entries
		}
	}
	m := make(map[string]any, len(entries))
	for _, entry := range entries {
		m[entry.Key.(string)] = entry.Value
	}
	return m
}

func checkDictionaryKey(seen map[any]bool, key any) error {
	rv := reflect.ValueOf(key)
	if !rv.IsValid() || rv.Kind() == reflect.Pointer && rv.IsNil() {
		return fmt.Errorf("%w: nil dictionary key", ErrInvalidCLIXML)
	}
	if !rv.Comparable() {
		// The ordered entries preserve reference-type keys, such as byte arrays,
		// even when a Go map cannot use them as keys.
		return nil
	}
	key = canonicalDictionaryKey(key)
	if seen[key] {
		return fmt.Errorf("%w: duplicate dictionary key of type %T", ErrInvalidCLIXML, key)
	}
	seen[key] = true
	return nil
}

func canonicalDictionaryKey(key any) any {
	type nanKey int
	switch k := key.(type) {
	case int:
		if k >= math.MinInt32 && k <= math.MaxInt32 {
			return int32(k)
		}
		return int64(k)
	case uint:
		if uint64(k) <= math.MaxUint32 {
			return uint32(k)
		}
		return uint64(k)
	case float32:
		if math.IsNaN(float64(k)) {
			return nanKey(32)
		}
	case float64:
		if math.IsNaN(k) {
			return nanKey(64)
		}
	case time.Time:
		return k.UTC()
	case UnspecifiedDateTime:
		type wallClock string
		return wallClock(k.Format(dateTimeLayout))
	case time.Duration:
		return TimeSpan(k / timeSpanTick)
	case Decimal:
		return canonicalDecimal(k)
	}
	return key
}

func canonicalDecimal(k Decimal) Decimal {
	negative := strings.HasPrefix(string(k), "-")
	whole, frac, _ := strings.Cut(strings.TrimLeft(string(k), "+-"), ".")
	whole, frac = strings.TrimLeft(whole, "0"), strings.TrimRight(frac, "0")
	if negative && (whole != "" || frac != "") {
		whole = "-" + whole
	}
	return Decimal(whole + "." + frac)
}
