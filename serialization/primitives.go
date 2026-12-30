package serialization

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/objects"
)

// Decimal is the exact base-10 representation of a .NET decimal.
type Decimal string

// Char is one UTF-16 code unit, the representation of a .NET Char.
type Char uint16

// URI is the serialized text of a .NET URI reference.
type URI string

// VersionString preserves the wire type of a .NET Version.
type VersionString string

// PowerShell versions have two to four nonnegative Int32 components.
func validateVersion(text string) error {
	count := 0
	for part := range strings.SplitSeq(text, ".") {
		count++
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 32)
		if err != nil || n < 0 || count > 4 {
			return fmt.Errorf("%w: invalid version component %d", ErrInvalidCLIXML, count)
		}
	}
	if count < 2 {
		return fmt.Errorf("%w: version requires major and minor components", ErrInvalidCLIXML)
	}
	return nil
}

// XMLDocument is the serialized text of a .NET XML document.
type XMLDocument string

// UnspecifiedDateTime is a wall-clock date and time with no time zone.
// The embedded time's location is ignored when encoding it.
type UnspecifiedDateTime struct {
	time.Time
}

// String formats the wall-clock date and time without a zone suffix.
func (dt UnspecifiedDateTime) String() string { return dt.Format(dateTimeLayout) }

// TimeSpan is a .NET duration in units of 100 nanoseconds.
type TimeSpan int64

const (
	timeSpanTick    = 100 * time.Nanosecond
	ticksPerSecond  = uint64(time.Second / timeSpanTick)
	ticksPerMinute  = 60 * ticksPerSecond
	ticksPerHour    = 60 * ticksPerMinute
	ticksPerDay     = 24 * ticksPerHour
	dateTimeLayout  = "2006-01-02T15:04:05.999999999"
	maxDecimalValue = "79228162514264337593543950335"
	maxZoneOffset   = int(14 * time.Hour / time.Second)
)

var (
	decimalPattern  = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)
	durationPattern = regexp.MustCompile(`^(-)?P(?:([0-9]+)D)?` +
		`(?:T(?:([0-9]+)H)?(?:([0-9]+)M)?(?:([0-9]+)(?:\.([0-9]+))?S)?)?$`)
	dateTimePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}` +
		`(?:\.[0-9]{1,7}0*)?(Z|[+-](?:0[0-9]|1[0-4]):[0-5][0-9])?$`)
)

func validateDecimal(s string) error {
	if !decimalPattern.MatchString(s) {
		return fmt.Errorf("invalid decimal %q", s)
	}
	digits := strings.TrimLeft(s, "+-")
	whole, fraction, _ := strings.Cut(digits, ".")
	fraction = strings.TrimRight(fraction, "0")
	coefficient := strings.TrimLeft(whole+fraction, "0")
	if len(fraction) > 28 || len(coefficient) > len(maxDecimalValue) ||
		len(coefficient) == len(maxDecimalValue) && coefficient > maxDecimalValue {
		return fmt.Errorf("decimal %q is outside the .NET decimal range or precision", s)
	}
	return nil
}

func parseTimeSpan(s string) (TimeSpan, error) {
	parts := durationPattern.FindStringSubmatch(s)
	if parts == nil || (parts[2] == "" && parts[3] == "" && parts[4] == "" && parts[5] == "") ||
		strings.HasSuffix(s, "T") {
		return 0, fmt.Errorf("invalid TimeSpan %q", s)
	}

	negative := parts[1] != ""
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	ticks, err := timeSpanTicks(parts[2:], limit)
	if err != nil {
		return 0, fmt.Errorf("TimeSpan %q: %w", s, err)
	}
	if ticks == uint64(math.MaxInt64)+1 {
		return math.MinInt64, nil
	}
	if ticks > math.MaxInt64 {
		return 0, fmt.Errorf("TimeSpan %q exceeds the representable range", s)
	}
	result := TimeSpan(ticks)
	if negative {
		result = -result
	}
	return result, nil
}

func timeSpanTicks(parts []string, limit uint64) (uint64, error) {
	var ticks uint64
	for i, unit := range []uint64{ticksPerDay, ticksPerHour, ticksPerMinute, ticksPerSecond} {
		part := parts[i]
		if part == "" {
			continue
		}
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil || value > (limit-ticks)/unit {
			return 0, fmt.Errorf("exceeds the representable range")
		}
		ticks += value * unit
	}
	fraction := strings.TrimRight(parts[4], "0")
	if len(fraction) > 7 {
		return 0, fmt.Errorf("cannot represent sub-tick precision")
	}
	if fraction != "" {
		fraction += strings.Repeat("0", 7-len(fraction))
		tickFraction, err := strconv.ParseUint(fraction, 10, 64)
		if err != nil || tickFraction > limit-ticks {
			return 0, fmt.Errorf("exceeds the representable range")
		}
		ticks += tickFraction
	}
	return ticks, nil
}

// String formats the duration in the day and time subset of XML Schema duration.
func (ts TimeSpan) String() string {
	var b strings.Builder
	var ticks uint64
	switch {
	case ts >= 0:
		ticks = uint64(ts)
	case ts == math.MinInt64:
		b.WriteByte('-')
		ticks = uint64(math.MaxInt64) + 1
	default:
		b.WriteByte('-')
		ticks = uint64(-ts)
	}
	b.WriteByte('P')
	if days := ticks / ticksPerDay; days != 0 {
		fmt.Fprintf(&b, "%dD", days)
		ticks %= ticksPerDay
		if ticks == 0 {
			return b.String()
		}
	}
	b.WriteByte('T')
	if hours := ticks / ticksPerHour; hours != 0 {
		fmt.Fprintf(&b, "%dH", hours)
		ticks %= ticksPerHour
		if ticks == 0 {
			return b.String()
		}
	}
	if minutes := ticks / ticksPerMinute; minutes != 0 {
		fmt.Fprintf(&b, "%dM", minutes)
		ticks %= ticksPerMinute
		if ticks == 0 {
			return b.String()
		}
	}
	fmt.Fprintf(&b, "%d", ticks/ticksPerSecond)
	if frac := ticks % ticksPerSecond; frac != 0 {
		b.WriteByte('.')
		b.WriteString(strings.TrimRight(fmt.Sprintf("%07d", frac), "0"))
	}
	b.WriteByte('S')
	return b.String()
}

func validateDateTime(t time.Time, unspecified bool) error {
	_, offset := t.Zone()
	if t.Year() < 1 || t.Year() > 9999 || time.Duration(t.Nanosecond())%timeSpanTick != 0 ||
		!unspecified && (offset < -maxZoneOffset || offset > maxZoneOffset || offset%60 != 0) {
		return fmt.Errorf("DateTime cannot represent %v", t)
	}
	return nil
}

func (s *Serializer) serializeDateTime(t time.Time, name *string, unspecified bool) error {
	if err := validateDateTime(t, unspecified); err != nil {
		return err
	}
	layout := dateTimeLayout + "-07:00"
	if unspecified {
		layout = dateTimeLayout
	} else if t.Location() == time.UTC {
		layout = time.RFC3339Nano
	}
	return s.writePrimitive("DT", name, t.Format(layout))
}

func parseDateTime(s string) (any, error) {
	parts := dateTimePattern.FindStringSubmatch(s)
	if parts == nil {
		return nil, fmt.Errorf("invalid DateTime %q", s)
	}
	unspecified := parts[1] == ""
	layout := time.RFC3339Nano
	if unspecified {
		layout = dateTimeLayout
	}
	t, err := time.Parse(layout, s)
	if err != nil {
		return nil, err
	}
	if err := validateDateTime(t, unspecified); err != nil {
		return nil, err
	}
	if unspecified {
		return UnspecifiedDateTime{Time: t}, nil
	}
	if _, offset := t.Zone(); offset == 0 && parts[1] != "Z" {
		t = t.In(time.FixedZone("", 0))
	}
	return t, nil
}

func formatFloat(value float64, size int) string {
	switch {
	case math.IsInf(value, 1):
		return "INF"
	case math.IsInf(value, -1):
		return "-INF"
	default:
		return strconv.FormatFloat(value, 'g', -1, size)
	}
}

func decodeSigned[T int8 | int16 | int32 | int64](text string, bits int) (any, error) {
	val, err := strconv.ParseInt(text, 10, bits)
	return T(val), err
}

func decodeUnsigned[T uint8 | uint16 | uint32 | uint64 | Char](text string, bits int) (any, error) {
	val, err := strconv.ParseUint(text, 10, bits)
	return T(val), err
}

// readScalarText joins XML text and CDATA without silently dropping child
// elements as DecodeElement into a string would.
func (d *Deserializer) readScalarText(se xml.StartElement) (string, error) {
	var text strings.Builder
	for {
		tok, err := d.dec.Token()
		if err != nil {
			return "", fmt.Errorf("decode <%s>: %w", se.Name.Local, err)
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			return "", fmt.Errorf("%w: unexpected child element in <%s>", ErrInvalidCLIXML, se.Name.Local)
		case xml.EndElement:
			return text.String(), nil
		}
	}
}

func (d *Deserializer) readEscapedString(se xml.StartElement) (string, error) {
	text, err := d.readScalarText(se)
	if err != nil {
		return "", err
	}
	decoded, err := decodeCLIXMLString(text)
	if err != nil {
		return "", fmt.Errorf("decode <%s>: %w", se.Name.Local, err)
	}
	return decoded, nil
}

func (d *Deserializer) deserializePrimitive(se xml.StartElement) (any, error) {
	tag := se.Name.Local
	switch tag {
	case "PR":
		return d.deserializeProgressRecord(se)
	case elemVersion:
		value, err := d.readEscapedString(se)
		if err != nil {
			return nil, err
		}
		if err := validateVersion(value); err != nil {
			return nil, err
		}
		if d.preserveTypes {
			return VersionString(value), nil
		}
		return value, nil
	}
	text, err := d.readScalarText(se)
	if err != nil {
		return nil, err
	}
	val, err := decodePrimitive(tag, text)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", tag, err)
	}
	return val, nil
}

func decodeTextualPrimitive(tag, text string) (any, bool, error) {
	switch tag {
	case "S", elemURI, elemXMLDocument, elemScriptBlock:
	default:
		return nil, false, nil
	}
	decoded, err := decodeCLIXMLString(text)
	if err != nil {
		return nil, true, err
	}
	switch tag {
	case elemURI:
		return URI(decoded), true, nil
	case elemXMLDocument:
		return XMLDocument(decoded), true, nil
	case elemScriptBlock:
		return &objects.ScriptBlock{Text: decoded}, true, nil
	default:
		return decoded, true, nil
	}
}

func decodePrimitive(tag, text string) (any, error) {
	if value, found, err := decodeTextualPrimitive(tag, text); found {
		return value, err
	}

	text = strings.TrimSpace(text)
	switch tag {
	case "B":
		return decodeBoolean(text)
	case "Sg":
		val, err := decodeFloat(text, 32)
		return float32(val), err
	case "Db":
		return decodeFloat(text, 64)
	case "D":
		return Decimal(text), validateDecimal(text)
	case "BA":
		return base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, text))
	case "G":
		return uuid.Parse(text)
	case "DT":
		return parseDateTime(text)
	case "TS":
		return parseTimeSpan(text)
	default:
		return decodeInteger(tag, text)
	}
}

func decodeFloat(text string, bits int) (float64, error) {
	// ParseFloat also accepts Go hexadecimal literals and digit separators.
	if strings.ContainsAny(text, "xX_") {
		return 0, fmt.Errorf("%w: invalid floating-point literal", ErrInvalidCLIXML)
	}
	return strconv.ParseFloat(text, bits)
}

func decodeBoolean(text string) (bool, error) {
	switch text {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q", text)
	}
}

func decodeInteger(tag, text string) (any, error) {
	switch tag {
	case "SB":
		return decodeSigned[int8](text, 8)
	case "I16":
		return decodeSigned[int16](text, 16)
	case "I32":
		return decodeSigned[int32](text, 32)
	case "I64":
		return decodeSigned[int64](text, 64)
	case "By":
		return decodeUnsigned[uint8](text, 8)
	case "U16":
		return decodeUnsigned[uint16](text, 16)
	case elemUInt32:
		return decodeUnsigned[uint32](text, 32)
	case elemUInt64:
		return decodeUnsigned[uint64](text, 64)
	case "C":
		return decodeUnsigned[Char](text, 16)
	default:
		return nil, fmt.Errorf("%w: CLIXML element <%s>", ErrUnsupportedType, tag)
	}
}

func (d *Deserializer) deserializeProgressRecord(se xml.StartElement) (*PSObject, error) {
	var record struct {
		Activity          string  `xml:"AV"`
		ActivityID        int32   `xml:"AI"`
		CurrentOperation  *string `xml:"S"`
		ParentActivityID  int32   `xml:"PI"`
		PercentComplete   int32   `xml:"PC"`
		RecordType        string  `xml:"T"`
		SecondsRemaining  int32   `xml:"SR"`
		StatusDescription string  `xml:"SD"`
	}
	if err := d.dec.DecodeElement(&record, &se); err != nil {
		return nil, fmt.Errorf("decode progress record: %w", err)
	}
	out := &PSObject{
		TypeNames: []string{typeNameProgressRecord, typeNameObject},
		Properties: map[string]any{
			progressActivityID:       record.ActivityID,
			progressCurrentOperation: nil,
			progressParentActivityID: record.ParentActivityID,
			progressPercentComplete:  record.PercentComplete,
			progressSecondsRemaining: record.SecondsRemaining,
		},
	}
	for _, field := range []struct {
		name string
		text *string
	}{
		{progressActivity, &record.Activity},
		{progressStatusDescription, &record.StatusDescription},
		{progressCurrentOperation, record.CurrentOperation},
	} {
		if field.text != nil {
			decoded, err := decodeCLIXMLString(*field.text)
			if err != nil {
				return nil, fmt.Errorf("decode progress record %s: %w", field.name, err)
			}
			out.Properties[field.name] = decoded
		}
	}
	switch record.RecordType {
	case progressTypeProcessing:
		out.Properties["RecordType"] = int32(0)
	case progressTypeCompleted:
		out.Properties["RecordType"] = int32(1)
	default:
		return nil, fmt.Errorf("invalid progress record type %q", record.RecordType)
	}
	return out, nil
}
