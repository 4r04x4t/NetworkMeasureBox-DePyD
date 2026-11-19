package specjson

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"nmb/tools/speccheck/speclimits"
)

// Codes of the decoder's refusals; speccheck reports them as check codes, and the vectors of area
// meta name them (brief F-07 4.15.2).
const (
	CodeSize      = "json_size"
	CodeBOM       = "json_bom"
	CodeUTF8      = "json_utf8"
	CodeSyntax    = "json_syntax"
	CodeDepth     = "json_depth"
	CodeDuplicate = "json_duplicate"
	CodeSurrogate = "json_surrogate"
	CodeInteger   = "json_integer"
	CodeNumber    = "json_number"
	CodeNFC       = "json_nfc"
)

// Error is one refusal: a stable code, the place and a message for people.
type Error struct {
	Code string
	Pos  Pos
	Msg  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d:%d: %s (%s)", e.Pos.Line, e.Pos.Col, e.Msg, e.Code)
}

// Limits bound one decode: the file size in bytes and the nesting depth of arrays and objects
// (the top-level object is depth 1).
type Limits struct {
	MaxBytes int
	MaxDepth int
}

// DefaultLimits are the limits of spec/meta/limits.json (spec_file_max, spec_depth), through the
// constants specgen generates from it.
func DefaultLimits() Limits {
	return Limits{MaxBytes: speclimits.SpecFileMax, MaxDepth: speclimits.SpecDepth}
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Decode reads one JSON value strictly (F-04.md 1.3 point 1): the whole input must be that value
// and white space.
func Decode(data []byte, lim Limits) (*Value, error) {
	if len(data) > lim.MaxBytes {
		return nil, &Error{Code: CodeSize, Pos: Pos{1, 1}, Msg: fmt.Sprintf("file of %d bytes, the limit is %d", len(data), lim.MaxBytes)}
	}
	d := &decoder{data: data, lim: lim, lines: lineStarts(data)}
	if bytes.HasPrefix(data, utf8BOM) {
		return nil, d.fail(CodeBOM, "the file starts with a byte order mark")
	}
	if off := firstInvalidUTF8(data); off >= 0 {
		d.pos = off
		return nil, d.fail(CodeUTF8, "not valid UTF-8")
	}
	d.skipSpace()
	v, err := d.value(1)
	if err != nil {
		return nil, err
	}
	d.skipSpace()
	if d.pos != len(d.data) {
		return nil, d.fail(CodeSyntax, "data after the JSON value")
	}
	return v, nil
}

type decoder struct {
	data  []byte
	pos   int
	lim   Limits
	lines []int
}

func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, c := range data {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func firstInvalidUTF8(data []byte) int {
	for i := 0; i < len(data); {
		r, n := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && n <= 1 {
			return i
		}
		i += n
	}
	return -1
}

func (d *decoder) where() Pos {
	line := sort.Search(len(d.lines), func(i int) bool { return d.lines[i] > d.pos })
	return Pos{Line: line, Col: d.pos - d.lines[line-1] + 1}
}

func (d *decoder) fail(code, msg string) *Error {
	return &Error{Code: code, Pos: d.where(), Msg: msg}
}

func (d *decoder) peek() byte {
	if d.pos >= len(d.data) {
		return 0
	}
	return d.data[d.pos]
}

func (d *decoder) skipSpace() {
	for d.pos < len(d.data) {
		switch d.data[d.pos] {
		case ' ', '\t', '\n', '\r':
			d.pos++
		default:
			return
		}
	}
}

func (d *decoder) value(depth int) (*Value, error) {
	if d.pos >= len(d.data) {
		return nil, d.fail(CodeSyntax, "unexpected end of the file")
	}
	pos := d.where()
	switch c := d.data[d.pos]; {
	case c == '{':
		return d.object(depth, pos)
	case c == '[':
		return d.array(depth, pos)
	case c == '"':
		s, err := d.str()
		return &Value{Kind: String, Str: s, Pos: pos}, err
	case c == '-' || (c >= '0' && c <= '9'):
		return d.number(pos)
	}
	return d.literal(pos)
}

func (d *decoder) literal(pos Pos) (*Value, error) {
	rest := d.data[d.pos:]
	for _, w := range []struct {
		text string
		v    Value
	}{{"true", Value{Kind: Bool, Bool: true}}, {"false", Value{Kind: Bool}}, {"null", Value{Kind: Null}}} {
		if bytes.HasPrefix(rest, []byte(w.text)) {
			d.pos += len(w.text)
			v := w.v
			v.Pos = pos
			return &v, nil
		}
	}
	for _, bad := range []string{"NaN", "Infinity", "+"} {
		if bytes.HasPrefix(rest, []byte(bad)) {
			return nil, d.fail(CodeNumber, "NaN, infinities and a leading '+' are not JSON numbers")
		}
	}
	return nil, d.fail(CodeSyntax, "expected a JSON value")
}

func (d *decoder) object(depth int, pos Pos) (*Value, error) {
	if depth > d.lim.MaxDepth {
		return nil, d.fail(CodeDepth, fmt.Sprintf("nesting deeper than %d levels", d.lim.MaxDepth))
	}
	d.pos++
	v := &Value{Kind: Object, Pos: pos}
	seen := map[string]int{}
	d.skipSpace()
	if d.peek() == '}' {
		d.pos++
		return v, nil
	}
	for {
		m, err := d.member(depth)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[m.Name]; dup {
			return nil, &Error{Code: CodeDuplicate, Pos: m.Pos, Msg: fmt.Sprintf("member %q appears twice", m.Name)}
		}
		seen[m.Name] = len(v.Members)
		v.Members = append(v.Members, m)
		if done, err := d.next('}'); done || err != nil {
			if len(v.Members) > indexMin {
				v.index = seen
			}
			return v, err
		}
	}
}

// next reads the separator after an element: true at the closing byte, false after a comma.
func (d *decoder) next(closing byte) (bool, error) {
	d.skipSpace()
	switch d.peek() {
	case ',':
		d.pos++
		d.skipSpace()
		return false, nil
	case closing:
		d.pos++
		return true, nil
	}
	return false, d.fail(CodeSyntax, fmt.Sprintf("expected ',' or '%c'", closing))
}

func (d *decoder) member(depth int) (Member, error) {
	pos := d.where()
	if d.peek() != '"' {
		return Member{}, d.fail(CodeSyntax, "expected a member name")
	}
	name, err := d.str()
	if err != nil {
		return Member{}, err
	}
	d.skipSpace()
	if d.peek() != ':' {
		return Member{}, d.fail(CodeSyntax, "expected ':'")
	}
	d.pos++
	d.skipSpace()
	v, err := d.value(depth + 1)
	return Member{Name: name, Value: v, Pos: pos}, err
}

func (d *decoder) array(depth int, pos Pos) (*Value, error) {
	if depth > d.lim.MaxDepth {
		return nil, d.fail(CodeDepth, fmt.Sprintf("nesting deeper than %d levels", d.lim.MaxDepth))
	}
	d.pos++
	v := &Value{Kind: Array, Pos: pos}
	d.skipSpace()
	if d.peek() == ']' {
		d.pos++
		return v, nil
	}
	for {
		item, err := d.value(depth + 1)
		if err != nil {
			return nil, err
		}
		v.Items = append(v.Items, item)
		if done, err := d.next(']'); done || err != nil {
			return v, err
		}
	}
}

func (d *decoder) number(pos Pos) (*Value, error) {
	start := d.pos
	if d.peek() == '-' {
		d.pos++
	}
	if bytes.HasPrefix(d.data[d.pos:], []byte("Infinity")) {
		return nil, d.fail(CodeNumber, "infinities are not JSON numbers")
	}
	if !d.numberGrammar() {
		return nil, &Error{Code: CodeSyntax, Pos: pos, Msg: "malformed number"}
	}
	v, code, msg := canonicalNumber(string(d.data[start:d.pos]))
	if code != "" {
		return nil, &Error{Code: code, Pos: pos, Msg: msg}
	}
	v.Pos = pos
	return v, nil
}

// numberGrammar reads the rest of a number token after its sign (RFC 8259 section 6).
func (d *decoder) numberGrammar() bool {
	if !d.digits(true) {
		return false
	}
	if d.peek() == '.' {
		d.pos++
		if !d.digits(false) {
			return false
		}
	}
	if c := d.peek(); c == 'e' || c == 'E' {
		d.pos++
		if c := d.peek(); c == '+' || c == '-' {
			d.pos++
		}
		return d.digits(false)
	}
	return true
}

// digits reads one or more digits; with intPart, a leading zero must stand alone (RFC 8259).
func (d *decoder) digits(intPart bool) bool {
	start := d.pos
	for d.pos < len(d.data) && d.data[d.pos] >= '0' && d.data[d.pos] <= '9' {
		d.pos++
	}
	n := d.pos - start
	return n > 0 && (!intPart || n == 1 || d.data[start] != '0')
}

func (d *decoder) str() (string, error) {
	start := d.where()
	d.pos++
	var b strings.Builder
	for {
		if d.pos >= len(d.data) {
			return "", d.fail(CodeSyntax, "unterminated string")
		}
		c := d.data[d.pos]
		switch {
		case c == '"':
			d.pos++
			return finishString(b.String(), start)
		case c == '\\':
			if err := d.escape(&b); err != nil {
				return "", err
			}
		case c < 0x20:
			return "", d.fail(CodeSyntax, "control character inside a string")
		default:
			b.WriteByte(c)
			d.pos++
		}
	}
}

func finishString(s string, start Pos) (string, error) {
	if off, ok := nfcSafe(s); !ok {
		return "", &Error{Code: CodeNFC, Pos: start, Msg: fmt.Sprintf("not in Unicode NFC, or not provably so (byte %d of the string)", off)}
	}
	return s, nil
}
