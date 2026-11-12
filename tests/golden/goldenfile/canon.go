// Package goldenfile loads, validates and compares the Phase 0 golden cases of the native build
// (brief F-05, sections 4 to 6): one JSON file per case under tests/golden/cases/, the review of
// each case against the fault register, the comparison of a native output with the reviewed
// expected output, and the language-neutral adapter protocol of the differential runs.
//
// The package is test-side: component packages import it from their _test.go files only, and it
// imports nothing of the product.
package goldenfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits of the strict loader (brief F-05 section 9).
const (
	// MaxFileBytes is the largest case or input file; larger inputs are generated at test time.
	MaxFileBytes = 1 << 20
	// maxDepth bounds the nesting of a JSON value, so a hostile file cannot exhaust the stack.
	maxDepth = 64
	// maxSafeInteger is 2^53: larger integers are written as decimal strings (brief 5.6).
	maxSafeInteger = 1 << 53
	// Shortest-form numbers use the plain decimal form for magnitudes in [1e-6, 1e21).
	plainMin = 1e-6
	plainMax = 1e21
)

// ErrTooLarge is returned for a file above MaxFileBytes.
var ErrTooLarge = errors.New("goldenfile: file larger than 1 MiB")

// ParseTree decodes one JSON value strictly: valid UTF-8 only, no duplicate object keys, at most
// maxDepth levels, integers up to 2^53, nothing after the value. Numbers come back as
// json.Number in their canonical text, so a tree encodes to exactly one canonical form.
func ParseTree(data []byte) (any, error) {
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	if !utf8.Valid(data) {
		return nil, errors.New("goldenfile: not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := readValue(dec, 0)
	if err != nil {
		return nil, fmt.Errorf("goldenfile: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("goldenfile: data after the JSON value")
	}
	return v, nil
}

func readValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("nesting deeper than %d levels", maxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			return readObject(dec, depth)
		case '[':
			return readArray(dec, depth)
		}
		return nil, fmt.Errorf("unexpected %q", t.String())
	case json.Number:
		return canonicalNumber(t)
	default:
		return t, nil
	}
}

func readObject(dec *json.Decoder, depth int) (any, error) {
	obj := map[string]any{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		if _, dup := obj[key]; dup {
			return nil, fmt.Errorf("duplicate key %q", key)
		}
		v, err := readValue(dec, depth+1)
		if err != nil {
			return nil, err
		}
		obj[key] = v
	}
	_, err := dec.Token()
	return obj, err
}

func readArray(dec *json.Decoder, depth int) (any, error) {
	arr := []any{}
	for dec.More() {
		v, err := readValue(dec, depth+1)
		if err != nil {
			return nil, err
		}
		arr = append(arr, v)
	}
	_, err := dec.Token()
	return arr, err
}

// canonicalNumber returns the one text form of a JSON number: an integer value up to 2^53 as an
// integer (so 1.0 is 1 and -0 is 0); any other value in its shortest round-trip binary64 form,
// plain for magnitudes in [1e-6, 1e21) and with an exponent outside. An integer above 2^53 is
// refused, in any form below 1e21 (9007199254740993, 1e16): it must be written as a decimal string
// (brief 5.6).
func canonicalNumber(n json.Number) (json.Number, error) {
	text := string(n)
	if !strings.ContainsAny(text, ".eE") {
		i, ok := new(big.Int).SetString(text, 10)
		if !ok {
			return "", fmt.Errorf("bad number %q", text)
		}
		if i.CmpAbs(big.NewInt(maxSafeInteger)) > 0 {
			return "", fmt.Errorf("integer %s above 2^53: write it as a string", text)
		}
		return json.Number(i.String()), nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return "", fmt.Errorf("number %q is not a binary64 value", text)
	}
	if a := math.Abs(f); f == math.Trunc(f) && a > maxSafeInteger && a < plainMax {
		// Its plain form would read back as an integer above 2^53, which is refused: the form
		// would not be canonical twice. It is an integer value above 2^53, so a string.
		return "", fmt.Errorf("number %s is an integer value above 2^53: write it as a string", text)
	}
	return json.Number(FormatShortest(f)), nil
}

// FormatShortest writes a finite binary64 value in the canonical number form of the case files
// and of the adapter protocol (ADAPTER_PROTOCOL.md, "Numbers").
func FormatShortest(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) <= maxSafeInteger {
		return strconv.FormatInt(int64(f), 10)
	}
	a := math.Abs(f)
	if a >= plainMin && a < plainMax {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'e', -1, 64)
}

// Canonical encodes a tree from ParseTree as a case file: keys sorted by bytes, two-space
// indent, a final newline.
func Canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := writeValue(&b, v, "\n"); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

// CanonicalLine encodes a tree as one protocol line: keys sorted, no insignificant white space,
// no final newline.
func CanonicalLine(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := writeValue(&b, v, ""); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// writeValue writes v; nl is "" for the compact form, otherwise the newline plus the current
// indent.
func writeValue(b *bytes.Buffer, v any, nl string) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case string:
		writeString(b, t)
	case json.Number:
		c, err := canonicalNumber(t)
		if err != nil {
			return err
		}
		b.WriteString(string(c))
	case map[string]any:
		return writeObject(b, t, nl)
	case []any:
		return writeArray(b, t, nl)
	default:
		return fmt.Errorf("goldenfile: cannot encode %T", v)
	}
	return nil
}

func writeObject(b *bytes.Buffer, obj map[string]any, nl string) error {
	if len(obj) == 0 {
		b.WriteString("{}")
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	inner, sep := deeper(nl)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(inner)
		writeString(b, k)
		b.WriteString(sep)
		if err := writeValue(b, obj[k], inner); err != nil {
			return err
		}
	}
	b.WriteString(nl)
	b.WriteByte('}')
	return nil
}

func writeArray(b *bytes.Buffer, arr []any, nl string) error {
	if len(arr) == 0 {
		b.WriteString("[]")
		return nil
	}
	inner, _ := deeper(nl)
	b.WriteByte('[')
	for i, v := range arr {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(inner)
		if err := writeValue(b, v, inner); err != nil {
			return err
		}
	}
	b.WriteString(nl)
	b.WriteByte(']')
	return nil
}

// deeper returns the newline-and-indent of the next level and the separator after a key.
func deeper(nl string) (inner, sep string) {
	if nl == "" {
		return "", ":"
	}
	return nl + "  ", ": "
}

// writeString escapes only '"', '\' and the control characters below U+0020 (brief 5.5).
func writeString(b *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
}

// ToTree converts any value that encoding/json can marshal into a tree of ParseTree's types.
func ToTree(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("goldenfile: %w", err)
	}
	return ParseTree(raw)
}
