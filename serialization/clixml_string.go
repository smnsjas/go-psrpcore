package serialization

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const hexDigits = "0123456789ABCDEF"

// decodeCLIXMLString decodes PowerShell's _xHHHH_ escape sequences in a CLIXML
// string value. PowerShell uses this proprietary encoding for control characters
// and characters above U+FFFF (encoded as UTF-16 surrogate pairs). An unpaired
// surrogate cannot be represented in UTF-8 and causes a decoding error.
//
// Examples:
//
//	"_x000D_"          → "\r"
//	"_x000A_"          → "\n"
//	"_x0000_"          → "\x00"
//	"_xD834__xDD1E_"   → "𝄞" (U+1D11E, surrogate pair)
//	"_x005F_x000D_"    → "_x000D_" (escaped underscore, literal text)
func decodeCLIXMLString(s string) (string, error) {
	// Fast path: if there's no _x or _X pattern, nothing to decode.
	if !containsCLIXMLEscape(s) {
		return s, nil
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		codeUnit, ok := readEscape(s[i:])
		if !ok {
			b.WriteByte(s[i])
			i++
			continue
		}
		i += 7
		if codeUnit >= 0xD800 && codeUnit <= 0xDBFF {
			if low, hasLow := readEscape(s[i:]); hasLow && low >= 0xDC00 && low <= 0xDFFF {
				b.WriteRune(utf16.DecodeRune(rune(codeUnit), rune(low)))
				i += 7
				continue
			}
		}
		if codeUnit >= 0xD800 && codeUnit <= 0xDFFF {
			return "", fmt.Errorf("%w: unpaired UTF-16 surrogate U+%04X in escaped string", ErrInvalidCLIXML, codeUnit)
		}
		b.WriteRune(rune(codeUnit))
	}
	return b.String(), nil
}

func readEscape(s string) (uint16, bool) {
	if len(s) < 7 || s[0] != '_' || (s[1] != 'x' && s[1] != 'X') || s[6] != '_' {
		return 0, false
	}
	for i := 2; i < 6; i++ {
		if !isHexDigit(s[i]) {
			return 0, false
		}
	}
	return parseHex4(s[2:6]), true
}

// encodeCLIXMLString encodes a Go string into PowerShell's CLIXML string format.
// Control characters (U+0000–U+001F, U+007F–U+009F) are encoded as _xHHHH_.
// Characters above U+FFFF are encoded as UTF-16 surrogate pairs (_xHHHH__xHHHH_).
// Underscores followed by 'x' or 'X' are escaped as _x005F_ to prevent ambiguity.
//
// This encoding is applied BEFORE XML escaping. The resulting string will only
// contain printable characters (plus standard XML-special chars like <, >, &).
func encodeCLIXMLString(s string) string {
	if !needsCLIXMLEncoding(s) {
		return s
	}

	var b strings.Builder
	b.Grow(len(s) + len(s)/4)

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])

		// Escape underscore before 'x'/'X' to prevent ambiguity with _xHHHH_ sequences.
		// Must happen before control char encoding (conceptually "step 1").
		if r == '_' && i+size < len(s) && (s[i+size] == 'x' || s[i+size] == 'X') {
			b.WriteString("_x005F_")
			i += size
			continue
		}

		if needsCLIXMLCharEscape(r) {
			// Supplementary characters are escaped as two UTF-16 code units.
			var buf [2]uint16
			for _, unit := range utf16.AppendRune(buf[:0], r) {
				writeHex4(&b, unit)
			}
		} else {
			b.WriteRune(r)
		}
		i += size
	}

	return b.String()
}

// needsCLIXMLEncoding reports whether the string contains any characters that
// require CLIXML _xHHHH_ encoding: control characters, supplementary plane
// characters, or underscore-x patterns that need escape-escaping.
func needsCLIXMLEncoding(s string) bool {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if needsCLIXMLCharEscape(r) {
			return true
		}
		// Check for _x or _X that needs escape-escaping.
		if r == '_' && i+size < len(s) && (s[i+size] == 'x' || s[i+size] == 'X') {
			return true
		}
		i += size
	}
	return false
}

// needsCLIXMLCharEscape reports whether a rune requires _xHHHH_ encoding.
func needsCLIXMLCharEscape(r rune) bool {
	return r <= 0x1F || // C0 control characters (null, tab, CR, LF, etc.)
		(r >= 0x7F && r <= 0x9F) || // DEL + C1 control characters
		(r >= 0xD800 && r <= 0xDFFF) || // Surrogates (shouldn't appear in valid Go strings)
		r >= 0xFFFE // Noncharacters disallowed in XML and supplementary plane characters.
}

// containsCLIXMLEscape reports whether the string might contain _xHHHH_ sequences.
func containsCLIXMLEscape(s string) bool {
	for i := 0; i < len(s)-1; i++ {
		if s[i] == '_' && (s[i+1] == 'x' || s[i+1] == 'X') {
			return true
		}
	}
	return false
}

// parseHex4 parses a 4-character hex string into a uint16.
// Caller must ensure s is exactly 4 valid hex digits.
func parseHex4(s string) uint16 {
	var val uint16
	for _, c := range s {
		val <<= 4
		switch {
		case c >= '0' && c <= '9':
			val |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			val |= uint16(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			val |= uint16(c - 'A' + 10)
		}
	}
	return val
}

// writeHex4 writes a _xHHHH_ escape sequence for a 16-bit code unit directly
// to the builder without any heap allocations (unlike fmt.Fprintf).
func writeHex4(b *strings.Builder, v uint16) {
	var buf [7]byte
	buf[0] = '_'
	buf[1] = 'x'
	buf[2] = hexDigits[v>>12&0xF]
	buf[3] = hexDigits[v>>8&0xF]
	buf[4] = hexDigits[v>>4&0xF]
	buf[5] = hexDigits[v&0xF]
	buf[6] = '_'
	b.Write(buf[:])
}

// isHexDigit reports whether a byte is a valid hexadecimal digit.
func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
