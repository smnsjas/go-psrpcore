package serialization

import (
	"strings"
	"testing"
)

const (
	plainMessage = "hello world"
	crlfMessage  = "line1\r\nline2"
	tabMessage   = "col1\tcol2"
	nullMessage  = "before\x00after"
	literalCR    = "_x000D_"
	upperXCR     = "_X000D_"
	escapedCR    = "_x005F_x000D_"
)

func assertDecodedString(t *testing.T, encoded, want string) {
	t.Helper()
	got, err := decodeCLIXMLString(encoded)
	if err != nil || got != want {
		t.Errorf("decode %q = %q, %v; want %q", encoded, got, err, want)
	}
}

func TestCLIXMLStringEscapePairs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		plain   string
		encoded string
	}{
		{"carriage return", "\r", literalCR},
		{"line feed", "\n", "_x000A_"},
		{"CRLF", "\r\n", "_x000D__x000A_"},
		{"horizontal tab", "\t", "_x0009_"},
		{"null code unit", "\x00", "_x0000_"},
		{"mixed text and controls", crlfMessage, "line1_x000D__x000A_line2"},
		{"escape-escaped underscore", literalCR, escapedCR},
		{"literal uppercase X", upperXCR, "_x005F_X000D_"},
		{"DEL code unit", "\x7f", "_x007F_"},
		{"C1 NEL", "\u0085", "_x0085_"},
		{"last C1 code unit", "\u009F", "_x009F_"},
		{"musical symbol", "\U0001D11E", "_xD834__xDD1E_"},
		{"grinning face", "\U0001F600", "_xD83D__xDE00_"},
	}

	s := NewSerializer()
	defer s.Close()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := encodeCLIXMLString(tt.plain); got != tt.encoded {
				t.Errorf("encoded %q, want %q", got, tt.encoded)
			}
			assertDecodedString(t, tt.encoded, tt.plain)
			data, err := s.SerializeRaw(tt.plain)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), tt.encoded) {
				t.Errorf("payload %s does not contain %q", data, tt.encoded)
			}
		})
	}
}

func TestDecodeCLIXMLStringVariants(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"escape at start", "_x000A_hello", "\nhello"},
		{"escape at end", "hello_x000A_", "hello\n"},
		{"double escaped underscore", "_x005F_x005F_", "_x005F_"},
		{"escaped underscore then real escape", "_x005F_x000A__x000D_", "_x000A_\r"},
		{"lowercase hex", "_x000d_", "\r"},
		{"uppercase X", upperXCR, "\r"},
		{"three escapes", "_x0041__x0042__x0043_", "ABC"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertDecodedString(t, tt.input, tt.expected)
		})
	}

	for _, malformed := range []string{"_x00GG_", "_x000", "_x000D", "_xZZZZ_"} {
		assertDecodedString(t, malformed, malformed)
	}
}

func TestCLIXMLStringPassThrough(t *testing.T) {
	t.Parallel()
	for _, literal := range []string{
		"", plainMessage, "_", "a_b", "a_1", "a_b_c", "Hello, World! 123", "caf\u00e9", "\u4e16\u754c", "<>&",
	} {
		if encoded := encodeCLIXMLString(literal); encoded != literal {
			t.Errorf("pass-through of %q encoded %q", literal, encoded)
		}
		assertDecodedString(t, literal, literal)
	}
}

func TestCLIXMLStringRoundTrip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
	}{
		{"plain text", plainMessage},
		{"empty", ""},
		{"control chars", "line1\r\nline2\ttab"},
		{"null byte", nullMessage},
		{"underscore x literal", "literal _x000D_ text"},
		{"underscore X literal", "literal _X000D_ text"},
		{"double underscore x", escapedCR},
		{"mixed escapes and text", "start_x000A_\r\nmiddle_xABCD_end"},
		{"treble clef emoji", "music: \U0001D11E"},
		{"supplementary in text", "hello \U0001F600 world"},
		{"complex mix", "treble clef\n _x0000_ _X0000_ \U0001D11E caf\u00e9"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := encodeCLIXMLString(tt.input)
			assertDecodedString(t, encoded, tt.input)
		})
	}
}

// TestCLIXMLStringComplexRoundTrip is modeled after psrpcore's COMPLEX_STRING test.
func TestCLIXMLStringComplexRoundTrip(t *testing.T) {
	t.Parallel()

	// This matches the Python psrpcore test case
	input := "treble clef\n _x0000_ _X0000_ \U0001D11E caf\u00e9 _x001G_"
	expectedEncoded := "treble clef_x000A_ _x005F_x0000_ _x005F_X0000_ _xD834__xDD1E_ caf\u00e9 _x005F_x001G_"

	encoded := encodeCLIXMLString(input)
	if encoded != expectedEncoded {
		t.Errorf("encode mismatch:\n  got:  %q\n  want: %q", encoded, expectedEncoded)
	}

	assertDecodedString(t, encoded, input)
}

// TestSerializeCLIXMLStringIntegration tests the full serialize→deserialize path.
func TestSerializeCLIXMLStringIntegration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
	}{
		{"basic string", "integration string"},
		{"with CRLF", crlfMessage},
		{"with tab", tabMessage},
		{"with null", nullMessage},
		{"literal escape pattern", "_x000D_ literal"},
		{"XML special chars", "<tag>&amp;"},
		{"mixed everything", "line1\r\n<b>bold</b>\t_x000A_ end"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewSerializer()
			data, err := s.Serialize(tt.input)
			if err != nil {
				t.Fatalf("Serialize failed: %v", err)
			}

			d := NewDeserializer()
			results, err := d.Deserialize(data)
			if err != nil {
				t.Fatalf("Deserialize failed: %v", err)
			}

			if len(results) != 1 {
				t.Fatalf("expected 1 result, got %d", len(results))
			}

			got, ok := results[0].(string)
			if !ok {
				t.Fatalf("expected string, got %T", results[0])
			}

			if got != tt.input {
				t.Errorf("round-trip mismatch:\n  input: %q\n  got:   %q", tt.input, got)
			}
		})
	}
}

// TestSerializeCLIXMLStringOutput verifies the serialized XML content.
func TestSerializeCLIXMLLiteralEscape(t *testing.T) {
	t.Parallel()
	s := NewSerializer()
	defer s.Close()
	data, err := s.SerializeRaw("_xABCD_")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "_x005F_xABCD_") {
		t.Errorf("literal escape serialized as %s", data)
	}
}

// TestDeserializeCLIXMLFromPowerShell tests decoding strings as PowerShell would send them.
func TestDeserializeCLIXMLFromPowerShell(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		clixml   string
		expected string
	}{
		{
			name:     "CRLF in string",
			clixml:   `<Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><S>line1_x000D__x000A_line2</S></Objs>`,
			expected: crlfMessage,
		},
		{
			name:     "tab in string",
			clixml:   `<Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><S>col1_x0009_col2</S></Objs>`,
			expected: tabMessage,
		},
		{
			name:     "escaped underscore preserves literal",
			clixml:   `<Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><S>_x005F_x000D_</S></Objs>`,
			expected: literalCR,
		},
		{
			name:     "surrogate pair",
			clixml:   `<Objs Version="1.1.0.1" xmlns="http://schemas.microsoft.com/powershell/2004/04"><S>_xD834__xDD1E_</S></Objs>`,
			expected: "\U0001D11E",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDeserializer()
			results, err := d.Deserialize([]byte(tt.clixml))
			if err != nil {
				t.Fatalf("Deserialize failed: %v", err)
			}

			if len(results) != 1 {
				t.Fatalf("expected 1 result, got %d", len(results))
			}

			got, ok := results[0].(string)
			if !ok {
				t.Fatalf("expected string, got %T", results[0])
			}

			if got != tt.expected {
				t.Errorf("got %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestNeedsCLIXMLCharEscape(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		r      rune
		expect bool
	}{
		{"null", 0x00, true},
		{"tab", 0x09, true},
		{"LF", 0x0A, true},
		{"CR", 0x0D, true},
		{"last C0", 0x1F, true},
		{"space", 0x20, false},
		{"printable A", 'A', false},
		{"tilde", '~', false},
		{"DEL", 0x7F, true},
		{"first C1", 0x80, true},
		{"NEL", 0x85, true},
		{"last C1", 0x9F, true},
		{"non-break space", 0xA0, false},
		{"BMP CJK", 0x4E16, false},
		{"last BMP", 0xFFFF, true},
		{"first supplementary", 0x10000, true},
		{"emoji", 0x1F600, true},
		{"treble clef", 0x1D11E, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := needsCLIXMLCharEscape(tt.r)
			if got != tt.expect {
				t.Errorf("needsCLIXMLCharEscape(%U) = %v, want %v", tt.r, got, tt.expect)
			}
		})
	}
}

func BenchmarkDecodeCLIXMLString(b *testing.B) {
	b.Run("no escapes", func(b *testing.B) {
		s := "hello world this is a normal string with no escapes"
		for b.Loop() {
			if _, err := decodeCLIXMLString(s); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("with escapes", func(b *testing.B) {
		s := "line1_x000D__x000A_line2_x0009_col2_x000D__x000A_line3"
		for b.Loop() {
			if _, err := decodeCLIXMLString(s); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("surrogate pair", func(b *testing.B) {
		s := "music _xD834__xDD1E_ and _xD83D__xDE00_ emoji"
		for b.Loop() {
			if _, err := decodeCLIXMLString(s); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkEncodeCLIXMLString(b *testing.B) {
	b.Run("no encoding needed", func(b *testing.B) {
		s := "hello world this is a normal string with no encoding needed"
		for b.Loop() {
			encodeCLIXMLString(s)
		}
	})
	b.Run("with control chars", func(b *testing.B) {
		s := "line1\r\nline2\tcol2\r\nline3"
		for b.Loop() {
			encodeCLIXMLString(s)
		}
	})
	b.Run("escape escape pattern", func(b *testing.B) {
		s := "literal _x000D_ and _X000A_ patterns"
		for b.Loop() {
			encodeCLIXMLString(s)
		}
	})
}
