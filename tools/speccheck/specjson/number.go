package specjson

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Integer limit of the profile: every integer within ±(2^53 − 1) (F-04.md 1.3 point 1); a larger
// value is a decimal string.
const maxSafeInteger = 1<<53 - 1

// Magnitudes written in plain decimal form; outside them a number takes an exponent. The same
// number form as the case files and the adapter protocol of F-05 (tests/golden/ADAPTER_PROTOCOL.md,
// "Numbers"), so the repository has one spelling of a number.
const (
	plainMin = 1e-6
	plainMax = 1e21
)

// canonicalNumber reads a number token (already checked against the JSON grammar) and returns
// its value with the canonical text, or a refusal code and message.
func canonicalNumber(text string) (*Value, string, string) {
	if !strings.ContainsAny(text, ".eE") {
		i, err := strconv.ParseInt(text, 10, 64)
		if err != nil || i > maxSafeInteger || i < -maxSafeInteger {
			return nil, CodeInteger, "integer outside ±(2^53 − 1): write it as a decimal string"
		}
		return &Value{Kind: Number, IsInt: true, Int: i, Float: float64(i), Str: strconv.FormatInt(i, 10)}, "", ""
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, CodeNumber, "number is not a finite binary64 value"
	}
	if a := math.Abs(f); f == math.Trunc(f) && a > maxSafeInteger && a < plainMax {
		// Its plain form would read back as an integer outside the limit.
		return nil, CodeInteger, "number is an integer value outside ±(2^53 − 1): write it as a decimal string"
	}
	return &Value{Kind: Number, Float: f, Str: FormatNumber(f)}, "", ""
}

// FormatNumber writes a finite binary64 value in its canonical form: an integer value within the
// limit as an integer (1.0 is 1, -0 is 0); any other value as the shortest decimal that reads
// back to the same value, plain for magnitudes in [1e-6, 1e21), with an exponent outside.
func FormatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) <= maxSafeInteger {
		return strconv.FormatInt(int64(f), 10)
	}
	if a := math.Abs(f); a >= plainMin && a < plainMax {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'e', -1, 64)
}

// escape reads one escape sequence starting at the backslash; a \u escape of a surrogate must be
// the high half of a pair followed by its low half (no lone surrogate, RFC 7493 2.1).
func (d *decoder) escape(b *strings.Builder) error {
	if d.pos+1 >= len(d.data) {
		return d.fail(CodeSyntax, "unterminated escape")
	}
	c := d.data[d.pos+1]
	if r, ok := simpleEscape(c); ok {
		b.WriteByte(r)
		d.pos += 2
		return nil
	}
	if c != 'u' {
		return d.fail(CodeSyntax, "unknown escape")
	}
	r, err := d.hex4(d.pos + 2)
	if err != nil {
		return err
	}
	d.pos += 6
	if utf16.IsSurrogate(r) {
		r, err = d.lowHalf(r)
		if err != nil {
			return err
		}
	}
	b.WriteRune(r)
	return nil
}

func simpleEscape(c byte) (byte, bool) {
	switch c {
	case '"', '\\', '/':
		return c, true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	}
	return 0, false
}

// lowHalf reads the low half of a surrogate pair after the high half hi.
func (d *decoder) lowHalf(hi rune) (rune, error) {
	if hi >= 0xDC00 || d.pos+1 >= len(d.data) || d.data[d.pos] != '\\' || d.data[d.pos+1] != 'u' {
		return 0, d.fail(CodeSurrogate, "lone surrogate in a \\u escape")
	}
	lo, err := d.hex4(d.pos + 2)
	if err != nil {
		return 0, err
	}
	r := utf16.DecodeRune(hi, lo)
	if r == 0xFFFD {
		return 0, d.fail(CodeSurrogate, "lone surrogate in a \\u escape")
	}
	d.pos += 6
	return r, nil
}

func (d *decoder) hex4(at int) (rune, error) {
	if at+4 > len(d.data) {
		return 0, d.fail(CodeSyntax, "short \\u escape")
	}
	var r rune
	for _, c := range d.data[at : at+4] {
		v, ok := hexDigit(c)
		if !ok {
			return 0, d.fail(CodeSyntax, "malformed \\u escape")
		}
		r = r<<4 | v
	}
	return r, nil
}

func hexDigit(c byte) (rune, bool) {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0'), true
	case c >= 'a' && c <= 'f':
		return rune(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return rune(c-'A') + 10, true
	}
	return 0, false
}
