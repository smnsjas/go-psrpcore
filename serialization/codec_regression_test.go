package serialization

import (
	"bytes"
	"embed"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smnsjas/go-psrpcore/objects"
)

//go:embed testdata/pwsh-*.xml
var powerShellFixtures embed.FS

func TestHostDefaultData(t *testing.T) {
	s := NewSerializer()
	defer s.Close()
	settings := objects.Console{
		ForegroundColor: 7, CursorSize: 25, CursorPosition: objects.Coordinates{X: 4, Y: 9},
		WindowSize: objects.Size{Width: 80, Height: 30}, WindowTitle: "A&B",
	}
	info := &objects.HostInfo{HostDefaultData: settings.DefaultData()}
	data, err := s.SerializeRaw(HostInfoToPSObject(info))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, []byte(`<I32 N="Key">`)) != 10 {
		t.Fatalf("expected ten numeric keys in %s", data)
	}
	for _, part := range []string{
		`<S N="T">System.ConsoleColor</S><I32 N="V">7</I32>`,
		`<I32 N="x">4</I32><I32 N="y">9</I32>`,
		`<I32 N="width">80</I32><I32 N="height">30</I32>`,
		`<S N="V">A&amp;B</S>`,
	} {
		if !bytes.Contains(data, []byte(part)) {
			t.Errorf("missing %s in %s", part, data)
		}
	}
	info.HostDefaultData.Data["CursorSize"] = int32(101)
	if _, err := s.SerializeRaw(HostInfoToPSObject(info)); err == nil {
		t.Error("accepted cursor size above 100%")
	}
	delete(info.HostDefaultData.Data, "CursorSize")
	if _, err := s.SerializeRaw(HostInfoToPSObject(info)); err == nil {
		t.Error("accepted incomplete host defaults")
	}
}

func readPowerShellFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := powerShellFixtures.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeFixture(t *testing.T, d *Deserializer, payload []byte) []any {
	t.Helper()
	values, err := d.Deserialize(payload)
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func TestPowerShellPrimitiveFixture(t *testing.T) {
	t.Parallel()

	d := NewDeserializer()
	defer d.Close()
	s := NewSerializer()
	defer s.Close()
	// Serialize from PowerShell with [Management.Automation.PSSerializer]::Serialize.
	values := decodeFixture(t, d, readPowerShellFixture(t, "pwsh-primitives.xml"))[0].([]any)
	want := []any{
		int8(-8), uint8(255), int16(-8), uint16(math.MaxUint16), uint32(42), uint64(math.MaxUint64),
		float32(0.5), Decimal("1.25"), TimeSpan(math.MinInt64),
		UnspecifiedDateTime{time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)},
		Char(65), URI("https://example.com/a"), &objects.ScriptBlock{Text: "1"}, math.Inf(1),
	}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("decoded primitives = %#v, want %#v", values, want)
	}
	data, err := s.Serialize(values)
	if err != nil {
		t.Fatal(err)
	}
	// These tags distinguish types or carry extra lexical information.
	for _, fragment := range []string{
		"<SB>-8</SB>", "<SBK>1</SBK>", "<Db>INF</Db>", "<DT>2026-03-04T00:00:00</DT>",
		"<TS>-P10675199DT2H48M5.4775808S</TS>",
	} {
		if !bytes.Contains(data, []byte(fragment)) {
			t.Errorf("payload missing %s: %s", fragment, data)
		}
	}
	got := decodeFixture(t, d, data)
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("primitive round trip = %#v", got)
	}
}

func TestPrimitiveWireValues(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()

	for _, tc := range []struct {
		value any
		wire  string
	}{
		{int8(math.MinInt8), "<SB>-128</SB>"},
		{uint8(math.MaxUint8), "<By>255</By>"},
		{int16(math.MinInt16), "<I16>-32768</I16>"},
		{uint16(math.MaxUint16), "<U16>65535</U16>"},
		{int32(math.MinInt32), "<I32>-2147483648</I32>"},
		{uint32(math.MaxUint32), "<U32>4294967295</U32>"},
		{int64(math.MinInt64), "<I64>-9223372036854775808</I64>"},
		{uint64(math.MaxUint64), "<U64>18446744073709551615</U64>"},
		{uuid.MustParse("00112233-4455-6677-8899-aabbccddeeff"), "<G>00112233-4455-6677-8899-aabbccddeeff</G>"},
		{URI("a?b&c"), "<URI>a?b&amp;c</URI>"},
		{XMLDocument("<a>_x0041_</a>"), "<XD>&lt;a&gt;_x005F_x0041_&lt;/a&gt;</XD>"},
	} {
		data, err := s.SerializeRaw(tc.value)
		if err != nil || string(data) != tc.wire {
			t.Errorf("SerializeRaw(%T) = %q, %v, want %q", tc.value, data, err, tc.wire)
		}
		if got := decodeFixture(t, d, []byte(tc.wire)); !reflect.DeepEqual(got, []any{tc.value}) {
			t.Errorf("decoded %s as %#v, want %T(%v)", tc.wire, got, tc.value, tc.value)
		}
	}
}

func TestTimeSpanCalendarUnits(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()

	// Windows PowerShell and PowerShell 7 convert whole years before months.
	const year = "P365D"
	for input, want := range map[string]string{
		"P0M":        "PT0S",
		"P1Y":        year,
		"-P1M":       "-P30D",
		"P11M":       "P330D",
		"P12M":       year,
		"P13M":       "P395D",
		"P1Y12M":     "P730D",
		"P1Y1M1DT1S": "P396DT1S",
		"P1MT1M":     "P30DT1M",
	} {
		values := decodeFixture(t, d, []byte("<TS>"+input+"</TS>"))
		if got := values[0].(TimeSpan).String(); got != want {
			t.Errorf("TimeSpan %q = %q, want %q", input, got, want)
		}
	}
	for _, input := range []string{
		"P", "-P", "P1YT", "P1M2Y", "P1M1M", "P1Y2", "P1Y10675199D",
		"P1Y10674834DT2H48M5.4775808S",
		"P9999999999999999999Y", "P9999999999999999999M", "P30000Y", "P360000M",
	} {
		if _, err := d.Deserialize([]byte("<TS>" + input + "</TS>")); err == nil {
			t.Errorf("accepted invalid or overflowing duration %q", input)
		}
	}
}

func TestScalarContent(t *testing.T) {
	t.Parallel()
	d := NewDeserializerWithEncryption(&mockEncryptor{})
	defer d.Close()

	for _, input := range []string{
		"<I32>1<S>2</S>3</I32>",
		"<Objs><S>valid</S><S>left<Nil/>right</S></Objs>",
		"<Version>1.<I32>2</I32>3</Version>",
		"<Obj><TN RefId='0'><T>System.<S/>String</T></TN></Obj>",
		"<Obj><ToString><S>text</S></ToString></Obj>",
		"<SS>YQ<Nil/>==</SS>",
	} {
		if got, err := d.Deserialize([]byte(input)); !errors.Is(err, ErrInvalidCLIXML) || got != nil {
			t.Errorf("Deserialize(%q) = %v, %v, want invalid CLIXML", input, got, err)
		}
	}
	if got, err := d.Deserialize([]byte("<S>truncated")); err == nil || got != nil {
		t.Errorf("truncated scalar = %v, %v", got, err)
	}

	// XML can split text across tokens, including in the middle of a CLIXML escape.
	const input = "<S/><S> &amp;<![CDATA[<x>]]>_x00<!--split-->0A_ </S><I32>1<![CDATA[2]]>3</I32>"
	want := []any{"", " &<x>\n ", int32(123)}
	if got := decodeFixture(t, d, []byte(input)); !reflect.DeepEqual(got, want) {
		t.Errorf("split scalar text = %#v, want %#v", got, want)
	}
}

func TestFloatText(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()

	// Go accepts hexadecimal floats and digit separators that PowerShell rejects.
	for _, input := range []string{
		"<Db>0x1p2</Db>", "<Sg>-0X1.8P+1</Sg>",
		"<Db>1_000</Db>", "<Sg>1e1_0</Sg>",
	} {
		if got, err := d.Deserialize([]byte(input)); err == nil || got != nil {
			t.Errorf("Deserialize(%q) = %v, %v, want an error", input, got, err)
		}
	}

	const input = "<Sg>+.5</Sg><Db>-1.25E+2</Db><Sg>-INF</Sg><Db>INF</Db><Db>NaN</Db>"
	got := decodeFixture(t, d, []byte(input))
	want := []any{float32(0.5), -125.0, float32(math.Inf(-1)), math.Inf(1)}
	if len(got) != len(want)+1 || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("decoded floats = %#v", got)
	}
	if last, ok := got[len(want)].(float64); !ok || !math.IsNaN(last) {
		t.Errorf("expected NaN, got %v", got[len(want)])
	}
}

func TestVersionValidation(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()
	for _, text := range []string{"0.0", "1.02.3", "1.2.3.2147483647"} {
		data, err := s.SerializeRaw(VersionString(text))
		if err != nil {
			t.Fatal(err)
		}
		d.SetPreserveTypes(true)
		if got := decodeFixture(t, d, data); !reflect.DeepEqual(got, []any{VersionString(text)}) {
			t.Errorf("version %q decoded as %#v", text, got)
		}
	}
	for _, text := range []string{"", "1", "1.", ".1", "1..2", "1.2.3.4.5", "1.-2", "1.a", "1.2147483648"} {
		if data, err := s.SerializeRaw(VersionString(text)); !errors.Is(err, ErrInvalidCLIXML) || data != nil {
			t.Errorf("encoded invalid version %q: %s, %v", text, data, err)
		}
		for _, preserve := range []bool{false, true} {
			d.SetPreserveTypes(preserve)
			if got, err := d.Deserialize([]byte("<Version>" + text + "</Version>")); !errors.Is(err, ErrInvalidCLIXML) || got != nil {
				t.Errorf("decoded invalid version %q: %v, %v", text, got, err)
			}
		}
	}
	bad := objects.Version{Major: 1, Minor: -2}
	for _, v := range []any{bad, &bad} {
		if data, err := s.SerializeRaw(v); !errors.Is(err, ErrInvalidCLIXML) || data != nil {
			t.Errorf("encoded invalid %T: %s, %v", v, data, err)
		}
	}
}

func TestMetadataUTF8(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	const invalid = "bad\xff"
	for _, v := range []any{
		&PSObject{TypeNames: []string{typeNameObject, invalid}},
		&TypedList{TypeNames: []string{invalid}},
		&PSRPEnum{Type: invalid},
		&PSRPEnum{Type: "System.DayOfWeek", ToString: invalid},
	} {
		if data, err := s.SerializeRaw(v); !errors.Is(err, ErrInvalidCLIXML) || data != nil {
			t.Errorf("encoded malformed metadata for %T: %s, %v", v, data, err)
		}
	}
}

func TestPrimitiveLimits(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()

	for _, input := range []any{
		Decimal("79228162514264337593543950336"),
		Decimal("0.00000000000000000000000000001"),
		time.Nanosecond,
		time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC),
	} {
		if data, err := s.SerializeRaw(input); err == nil || data != nil {
			t.Errorf("SerializeRaw(%v) = %q, %v", input, data, err)
		}
	}
	for _, input := range []string{
		"<By>256</By>",
		"<SB>-129</SB>",
		"<I16>32768</I16>",
		"<U64>18446744073709551616</U64>",
		"<B>maybe</B>",
		"<TS>P10675199DT2H48M5.4775808S</TS>",
		"<TS>PT0.00000001S</TS>",
		"<DT>2026-01-01T00:00:00.00000001Z</DT>",
		"<Unknown/>",
	} {
		if got, err := d.Deserialize([]byte(input)); err == nil || got != nil {
			t.Errorf("Deserialize(%q) = %v, %v", input, got, err)
		}
	}
	wide := int64(1) << 40
	if int64(int(wide)) == wide {
		data, err := s.SerializeRaw(int(wide))
		if err != nil || string(data) != "<I64>1099511627776</I64>" {
			t.Errorf("wide int serialized to %s, %v", data, err)
		}
	}
}

func TestDistinctPropertySetsAndEscapedNames(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	s := NewSerializer()
	defer s.Close()

	const key = "A & B \"_x0041_\"\n"
	obj := &PSObject{
		Value: int32(3),
		Properties: map[string]any{
			key: "adapted",
			"":  uint8(8),
		},
		Members: map[string]any{
			key:     nil,
			"group": MemberSet{"child": "grouped"},
			"other": "preserved",
		},
		OrderedMemberKeys: []string{key, key},
	}
	data, err := s.SerializeRaw(obj)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeFixture(t, d, data)[0].(*PSObject)
	if got.Value != obj.Value || !reflect.DeepEqual(got.Properties, obj.Properties) || !reflect.DeepEqual(got.Members, obj.Members) {
		t.Errorf("stored %#v and got %#v; payload %s", obj, got, data)
	}
	if v, ok := got.Get(key); !ok || v != nil {
		t.Errorf("member did not shadow adapted property: %v, %t", v, ok)
	}
	if v, ok := got.Get(""); !ok || v != uint8(8) {
		t.Errorf("adapted property fallback = %v, %t", v, ok)
	}
}

func TestPowerShellCollectionFixture(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	s := NewSerializer()
	defer s.Close()

	data := readPowerShellFixture(t, "pwsh-collections.xml")
	values := decodeFixture(t, d, data)[0].([]any)
	withLabel := values[0].(*PSObject)
	if label, _ := withLabel.Get("Label"); label != "example" || !reflect.DeepEqual(withLabel.Value, []any{int32(1), int32(2)}) {
		t.Fatalf("extended ArrayList = %#v", withLabel)
	}
	for i, tag := range []string{elemQueue, elemStack} {
		obj := values[i+1].(*PSObject)
		if obj.collectionTag != tag || !reflect.DeepEqual(obj.Value, []any{int32(i + 1)}) {
			t.Errorf("%s (%d) = %#v", tag, i, obj)
		}
	}
	typed := values[3].(Dictionary)
	if len(typed) != 2 {
		t.Fatalf("typed hashtable = %#v", typed)
	}
	got := make(map[any]any, len(typed))
	for _, entry := range typed {
		got[entry.Key] = entry.Value
	}
	if got["One"] != int32(1) || got[int32(42)] != "forty" {
		t.Fatalf("typed keys = %#v", got)
	}
	ordered := values[4].(*PSObject).Value
	if !reflect.DeepEqual(ordered, Dictionary{{"Z", int32(1)}, {"A", int32(2)}}) {
		t.Errorf("ordered dictionary = %#v", ordered)
	}
	encoded, err := s.SerializeRaw(values)
	if err != nil {
		t.Fatal(err)
	}
	if out := decodeFixture(t, d, encoded); len(out) != 1 || !reflect.DeepEqual(out[0], values) {
		t.Fatalf("collection round trip = %#v", out)
	}
}

func TestWrappedWireValues(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	d.SetPreserveTypes(true)
	s := NewSerializer()
	defer s.Close()

	for _, tc := range []struct {
		body  string
		value any
	}{
		{`<STK><I32>3</I32><I32>2</I32><I32>1</I32></STK>`, []any{int32(3), int32(2), int32(1)}},
		{`<QUE><I32>1</I32><I32>2</I32><I32>3</I32></QUE>`, []any{int32(1), int32(2), int32(3)}},
		{`<LST><S>a</S><S>b</S></LST>`, []any{"a", "b"}},
		{`<IE><S>a</S><S>b</S></IE>`, []any{"a", "b"}},
		{`<TN RefId="0"><T>Flags</T><T>System.Enum</T></TN><ToString>All</ToString><U32>4294967295</U32>`, uint32(math.MaxUint32)},
	} {
		wire := `<Obj RefId="0">` + tc.body + `</Obj>`
		obj := decodeFixture(t, d, []byte(wire))[0].(*PSObject)
		if !reflect.DeepEqual(obj.Value, tc.value) {
			t.Errorf("decoded %s as %#v, want %#v", tc.body, obj.Value, tc.value)
		}
		if data, err := s.SerializeRaw(obj); err != nil || string(data) != wire {
			t.Errorf("re-encoded %s as %s, %v", wire, data, err)
		}
	}
}

func TestGenericMapOrder(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	// A generic map sorts by Go type and then by the formatted key, even
	// for numbers. Keys with identical display text can have different types.
	entries := Dictionary{
		{false, "flag"},
		{int32(10), "ten"},
		{int32(2), "two"},
		{VersionString("1.2"), "version"},
		{"1.2", "string"},
		{uint64(2), "unsigned"},
	}
	m := make(map[any]any, len(entries))
	for _, entry := range entries {
		m[entry.Key] = entry.Value
	}
	want, err := s.SerializeRaw(entries)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		got, err := s.SerializeRaw(m)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("generic map order: %s, %v", got, err)
		}
	}
	var nilKey *PSObject
	m[nilKey] = nil
	if _, err := s.SerializeRaw(m); !errors.Is(err, ErrInvalidCLIXML) {
		t.Errorf("typed nil key: %v", err)
	}
}

func TestGenericMapEqualSortKeys(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	const label = "same display text"
	a, b := &PSObject{ToString: label}, &PSObject{ToString: label}
	data, err := s.SerializeRaw(map[any]any{a: 1, b: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := NewDeserializer()
	defer d.Close()
	items := decodeFixture(t, d, data)[0].(Dictionary)
	if len(items) != 2 || items[0].Key == items[1].Key || items[0].Value == items[1].Value {
		t.Fatalf("lost entries with equal display text: %#v", items)
	}
}

func TestStringKeyFidelityAndDictionaryCollisions(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()

	value := map[string]any{"": nil, "_x0041_": int32(1), "A": int32(2), "A & B": "xml literal"}
	data, err := s.SerializeRaw(value)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeFixture(t, d, data)
	if len(got) != 1 || !reflect.DeepEqual(got[0], value) {
		t.Fatalf("map payload %s decoded as %#v", data, got)
	}
	// A Version and a string with identical text remain distinct keys.
	const versionText = "1.2"
	versions := Dictionary{{VersionString(versionText), true}, {versionText, false}}
	versionData, err := s.SerializeRaw(versions)
	if err != nil {
		t.Fatal(err)
	}
	got = decodeFixture(t, d, versionData)
	if len(got) != 1 || !reflect.DeepEqual(got[0], versions) {
		t.Fatalf("version-key payload decoded as %#v", got)
	}

	duplicate := []byte(`<DCT><En><S N="Key">A</S><Nil N="Value"/></En><En><S N="Key">_x0041_</S><Nil N="Value"/></En></DCT>`)
	if _, err := d.Deserialize(duplicate); !errors.Is(err, ErrInvalidCLIXML) {
		t.Errorf("decoded duplicate keys: %v", err)
	}
	if _, err := s.SerializeRaw(map[any]any{int(1): "native", int32(1): "fixed"}); !errors.Is(err, ErrInvalidCLIXML) {
		t.Errorf("encoded colliding key types: %v", err)
	}
}

func TestToStringPresence(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()
	for _, preserve := range []bool{false, true} {
		d.SetPreserveTypes(preserve)
		for _, body := range []string{"<I32>42</I32>", "<LST></LST>", "<DCT></DCT>"} {
			input := `<Obj RefId="0"><ToString></ToString>` + body + "</Obj>"
			obj, ok := decodeFixture(t, d, []byte(input))[0].(*PSObject)
			if !ok || obj.String() != "" {
				t.Fatalf("lost explicit empty display text for %s", input)
			}
			got, err := s.SerializeRaw(obj)
			if err != nil || string(got) != input {
				t.Errorf("round trip %s: %s, %v", input, got, err)
			}
		}
	}
	absent := decodeFixture(t, d, []byte("<Obj><I32>42</I32></Obj>"))[0].(*PSObject)
	if absent.HasToString() || absent.String() != "42" {
		t.Fatal("missing display string should fall back to the value")
	}
	absent.ToStringSet = true
	if data, err := s.SerializeRaw(absent); err != nil || !bytes.Contains(data, []byte("<ToString></ToString>")) {
		t.Errorf("explicit empty display text: %s, %v", data, err)
	}
	for _, first := range []string{"", "original display text"} {
		input := "<Obj><ToString>" + first + "</ToString><ToString>second</ToString></Obj>"
		if _, err := d.Deserialize([]byte(input)); !errors.Is(err, ErrInvalidCLIXML) {
			t.Errorf("duplicate display text: %v", err)
		}
	}
}

func TestCollectionDepth(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	s := NewSerializer()
	defer s.Close()
	for _, leaf := range []any{int32(1), nil} {
		value := leaf
		for i := 1; i < DefaultMaxRecursionDepth; i++ {
			value = []any{value}
		}
		data, err := s.SerializeRaw(value)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeFixture(t, d, data); !reflect.DeepEqual(got[0], value) {
			t.Fatal("nested list changed")
		}
		if _, err := s.SerializeRaw([]any{value}); !errors.Is(err, ErrMaxRecursionDepth) {
			t.Errorf("encoder beyond limit: %v", err)
		}
		if _, err := d.Deserialize([]byte("<LST>" + string(data) + "</LST>")); !errors.Is(err, ErrMaxRecursionDepth) {
			t.Errorf("decoder beyond limit: %v", err)
		}
	}
}

func TestTypedListIdentity(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()
	d.SetPreserveTypes(true)
	list := &TypedList{TypeNames: []string{"Example.List"}}
	list.Items = []any{list}
	for range 2 {
		data, err := s.SerializeMultipleRaw(list, list)
		if err != nil {
			t.Fatal(err)
		}
		got := decodeFixture(t, d, data)
		obj := got[0].(*PSObject)
		if got[1] != obj || obj.Value.([]any)[0] != obj {
			t.Fatal("typed list identity lost")
		}
	}
}

func TestDocumentReferencesAndRawSequence(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializerWithMaxDepth(4)
	defer d.Close()

	node := &PSObject{Members: make(map[string]any)}
	node.Members["Self"] = node
	for range 2 {
		data, err := s.SerializeMultipleRaw(node, node, "last")
		if err != nil {
			t.Fatal(err)
		}
		results := decodeFixture(t, d, data)
		if len(results) != 3 || results[2] != "last" {
			t.Fatalf("decoded %d roots", len(results))
		}
		first, ok := results[0].(*PSObject)
		if !ok || first != results[1] || first.Members["Self"] != first {
			t.Fatal("references did not preserve object identity")
		}
	}
	for _, input := range []string{
		`<Ref RefId="0"/>`,
		`<Obj><TNRef RefId="0"/></Obj>`,
		`<Objs><S>first</S></Objs><S>trailing</S>`,
		`<S>first</S>trailing`,
	} {
		if _, err := d.Deserialize([]byte(input)); !errors.Is(err, ErrInvalidCLIXML) {
			t.Errorf("Deserialize(%q) = %v", input, err)
		}
	}
	d.Reset()
	if result := decodeFixture(t, d, []byte("<S>ready</S>")); len(result) != 1 || result[0] != "ready" {
		t.Errorf("result after reset = %#v", result)
	}
	if _, err := d.Deserialize([]byte("<Obj><Obj><Obj><Obj><Obj/></Obj></Obj></Obj></Obj>")); !errors.Is(err, ErrMaxRecursionDepth) {
		t.Errorf("custom depth limit did not survive reset: %v", err)
	}

	cyclicList := `<Obj RefId="list"><LST><Ref RefId="list"/></LST></Obj><Ref RefId="list"/>`
	results := decodeFixture(t, d, []byte(cyclicList))
	list := results[0].(*PSObject)
	if list.Value.([]any)[0] != list || list != results[1] {
		t.Fatal("collection references did not retain the initial object")
	}
}

func TestEmptyRefIDAndAnonymousList(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	// An empty RefId is distinct from an omitted attribute (MS-PSRP 2.2.5.2.1.1).
	const data = `<Obj RefId=""><LST><Ref RefId=""/><Obj><LST><I32>7</I32></LST></Obj></LST></Obj>`
	obj := decodeFixture(t, d, []byte(data))[0].(*PSObject)
	items := obj.Value.([]any)
	if items[0] != obj || !reflect.DeepEqual(items[1], []any{int32(7)}) {
		t.Fatalf("self-reference preserved = %v, anonymous list = %T", items[0] == obj, items[1])
	}
}

const remoteOptionsType = "System.Management.Automation.RemoteStreamOptions"

func TestPowerShellCommandFixture(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()

	p := objects.NewPowerShell()
	p.ApartmentState = 0
	p.RemoteStreamOptions = 0
	p.AddToHistory = true
	p.History = new("original invocation")
	p.RedirectShellErrorOutputToOutput = true
	p.HostInfo.IsHostNull = false
	p.AddCommand("param($a,$b) $b", true)
	p.Commands[0].UseLocalScope = true
	p.Commands[0].MergeMyResult = "Error"
	p.AddParameter("", nil)
	p.AddParameter("", "following")

	data, err := s.SerializeRaw(p)
	if err != nil {
		t.Fatal(err)
	}
	root := decodeFixture(t, d, data)[0].(*PSObject).Members
	apartment := root["ApartmentState"].(*PSObject)
	streamOptions := root["RemoteStreamOptions"].(*PSObject)
	if apartment.Value != int32(0) || apartment.TypeNames[0] != "System.Threading.ApartmentState" ||
		streamOptions.Value != int32(0) || streamOptions.TypeNames[0] != remoteOptionsType ||
		root["AddToHistory"] != true || root["HostInfo"].(*PSObject).Members["_isHostNull"] != false {
		t.Errorf("pipeline options = %#v", root)
	}
	inner := root["PowerShell"].(*PSObject).Members
	if inner["History"] != *p.History || inner["RedirectShellErrorOutputPipe"] != true {
		t.Errorf("inner pipeline options = %#v", inner)
	}

	// Generated via Command.ToPSObjectForRemoting(2.3) and PSSerializer.
	want := decodeFixture(t, d, readPowerShellFixture(t, "pwsh-command.xml"))[0]
	command := inner["Cmds"].([]any)[0]
	if !reflect.DeepEqual(command, want) {
		t.Errorf("encoded command = %#v, PowerShell command = %#v", command, want)
	}

	p.Commands[0].UseLocalScope = false
	p.Commands[0].UseLocalScopeSet = true
	if scope := CommandToPSObject(&p.Commands[0]).Members["UseLocalScope"]; scope != false {
		t.Errorf("explicit scope false = %v", scope)
	}
	p.Commands[0].MergeMyResult = "All"
	if merge := CommandToPSObject(&p.Commands[0]).Members["MergeInformation"].(*PSRPEnum).Value; merge != 1 {
		t.Errorf("merging all streams did not include information: %d", merge)
	}
	p.Commands[0].MergeMyResult = "invalid"
	if _, err := s.Serialize(p); err == nil {
		t.Error("invalid command merge did not fail serialization")
	}
	p.ApartmentState = -1
	if _, err := s.Serialize(p); err == nil {
		t.Error("invalid apartment state did not fail serialization")
	}
}

func TestPipelineOptionsAndRedirection(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	d := NewDeserializer()
	defer d.Close()
	p := objects.NewPowerShell()
	p.IsNested = true
	p.AddCommand("a", false)
	p.AddCommand("b", true)
	p.Commands[1].Redirection = &objects.CommandRedirection{
		From: 2, To: 1, Previous: 3, Error: 4, Warning: 8, Verbose: 16, Debug: 32, Information: 64,
	}
	for mask := 0; mask <= 15; mask++ {
		p.RemoteStreamOptions = mask
		data, err := s.SerializeRaw(p)
		if err != nil {
			t.Fatal(err)
		}
		root := decodeFixture(t, d, data)[0].(*PSObject).Members
		options := root["RemoteStreamOptions"].(*PSObject)
		if options.Value != int32(mask) || options.TypeNames[0] != remoteOptionsType {
			t.Errorf("mask %d = %#v", mask, options)
		}
		checkRedirection(t, root)
	}
	for _, invalid := range []int{-1, 16} {
		p.RemoteStreamOptions = invalid
		if _, err := s.SerializeRaw(p); err == nil {
			t.Errorf("accepted remote stream options %d", invalid)
		}
	}
}

func TestDecodeUnpairedSurrogate(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	tests := []struct {
		name string
		xml  string
	}{
		{"high surrogate", `<S>_xD800_</S>`},
		{"another high surrogate", `<S>_xD801_</S>`},
		{"low surrogate", `<S>_xDC00_</S>`},
		{"nonadjacent pair", `<S>_xD800_ _xDC00_</S>`},
		{"adapted property", `<Obj><Props><S N="_xD800_">value</S></Props></Obj>`},
		{"extended property", `<Obj><MS><S N="_xD800_">value</S></MS></Obj>`},
		{"direct property", `<Obj><S N="_xD800_">value</S></Obj>`},
		{"type name", `<Obj><TN><T>Example_xD800_</T></TN></Obj>`},
		{"display text", `<Obj><ToString>example_xD800_</ToString></Obj>`},
		{"dictionary key", `<DCT><En><S N="Key">_xD801_</S><Nil N="Value"/></En></DCT>`},
		{"script block", `<SBK>_xD801_</SBK>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := d.Deserialize([]byte(tt.xml))
			if !errors.Is(err, ErrInvalidCLIXML) || result != nil {
				t.Errorf("Deserialize returned %v, %v; want a decoding error", result, err)
			}
		})
	}
}

func TestDecodeSurrogatePairAndLiteral(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	values := decodeFixture(t, d, []byte(`<S>_xD834__xDD1E_</S><S>_x005F_xD800_</S><S>�</S><C>55296</C>`))
	want := []any{"𝄞", "_xD800_", "�", Char(0xD800)}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("decoded %v, want %v", values, want)
	}
}

func TestDateTimeUTCAndExplicitOffset(t *testing.T) {
	t.Parallel()
	d := NewDeserializer()
	defer d.Close()
	s := NewSerializer()
	defer s.Close()

	// PowerShell serializes UTC with Z and a local date with a numeric offset.
	for _, suffix := range []string{"Z", "+00:00", "-04:00"} {
		input := "<DT>2026-03-04T00:00:00" + suffix + "</DT>"
		values := decodeFixture(t, d, []byte(input))
		got := values[0].(time.Time)
		if (got.Location() == time.UTC) != (suffix == "Z") {
			t.Errorf("%s decoded with zone %v", input, got.Location())
		}
		wire, err := s.SerializeRaw(got)
		if err != nil || string(wire) != input {
			t.Errorf("round trip %q produced %q, %v", input, wire, err)
		}
	}
}

func TestPreserveCollectionTypesAndReferences(t *testing.T) {
	t.Parallel()
	const listType = "System.Collections.ArrayList"
	const xml = `<Objs><Obj RefId="0"><TN><T>` + listType + `</T></TN><LST><I32>7</I32></LST></Obj>` +
		`<Ref RefId="0"/><Version>2.3</Version></Objs>`
	d := NewDeserializer()
	defer d.Close()
	defaultValues := decodeFixture(t, d, []byte(xml))
	if got, ok := defaultValues[0].([]any); !ok || !reflect.DeepEqual(got, []any{int32(7)}) {
		t.Fatalf("default collection = %#v", defaultValues[0])
	}
	if _, ok := defaultValues[2].(string); !ok {
		t.Errorf("default version type = %T", defaultValues[2])
	}

	d.SetPreserveTypes(true)
	d.Reset()
	typed := decodeFixture(t, d, []byte(xml))
	verifyPreservedValues := func(got []any) {
		t.Helper()
		if len(got) != 3 {
			t.Fatalf("decoded %d values, want 3", len(got))
		}
		list, ok := got[0].(*PSObject)
		if !ok || got[1] != list || !reflect.DeepEqual(list.TypeNames, []string{listType}) ||
			!reflect.DeepEqual(list.Value, []any{int32(7)}) {
			t.Fatalf("type names, list contents, or reference did not survive: %#v", got)
		}
		if got[2] != VersionString("2.3") {
			t.Errorf("preserved version = %#v", got[2])
		}
	}
	verifyPreservedValues(typed)

	s := NewSerializer()
	defer s.Close()
	reencoded, err := s.SerializeMultipleRaw(typed...)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(reencoded, []byte(`<Ref RefId="0"/>`)) || !bytes.Contains(reencoded, []byte(`<Version>2.3</Version>`)) {
		t.Errorf("reencoded document lost wire type or reference: %s", reencoded)
	}
	verifyPreservedValues(decodeFixture(t, d, reencoded))
}

func checkRedirection(t *testing.T, root map[string]any) {
	t.Helper()
	inner := root["PowerShell"].(*PSObject).Members
	cmds := inner["Cmds"].([]any)
	if root["IsNested"] != true || inner["IsNested"] != true || len(cmds) != 2 || cmds[0].(*PSObject).Members["Cmd"] != "a" {
		t.Fatal("pipeline nesting or command order lost")
	}
	second := cmds[1].(*PSObject).Members
	if second["Cmd"] != "b" || second["IsScript"] != true {
		t.Fatal("missing script command")
	}
	for field, want := range map[string]int32{
		"MergeMyResult": 2, "MergeToResult": 1, "MergePreviousResults": 3, "MergeError": 4,
		"MergeWarning": 8, "MergeVerbose": 16, "MergeDebug": 32, "MergeInformation": 64,
	} {
		enum := second[field].(*PSObject)
		if enum.Value != want || enum.TypeNames[0] != pipelineResultType {
			t.Errorf("%s = %#v", field, enum)
		}
	}
}
