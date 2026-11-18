// Package pyjson writes JSON byte for byte as Python's json.dumps does with its defaults, for
// the bridge files that remaining Python readers read during the migration (F-04c 3.9.4; brief
// C-03 3.11.7; O-F04-347). Some of those readers match bytes, not JSON (bin/nmb-helper@ad3758c:519
// greps for '"state": "running"'), so the form must be exact:
//
//   - separators: without indent the item separator is ", " and the key separator ": "; with an
//     indent the item separator is "," followed by a newline and the indentation, and the key
//     separator stays ": " (netd_state.json, daemon.py@ad3758c:199, uses indent=2);
//   - floats in Python's repr form: the shortest digits that read back to the same binary64,
//     fixed notation when the decimal exponent is from -4 up to but not including 16, with ".0"
//     added to an integral value ("0.0", "1731340000.5"), otherwise "<d>[.<ddd>]e<sign><two or
//     more digits>" ("1e+16", "1e-05");
//   - ensure_ascii: '"' and '\' escaped, \b \f \n \r \t as such, every other character below
//     U+0020, U+007F and every character outside ASCII as lower-case \uxxxx, a character outside
//     the BMP as a surrogate pair;
//   - members in the order given (an Object keeps its order), each key once, no final newline.
//
// NaN and the infinities, which json.dumps writes as NaN and Infinity (not JSON), are refused,
// as are strings that are not UTF-8 (a Python str cannot hold them).
package pyjson

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Object is a JSON object whose members keep their order (Python's dict order).
type Object []Member

// Member is one member of an Object.
type Member struct {
	Key   string
	Value any
}

// maxDepth bounds the nesting of a value.
const maxDepth = 64

// Encode is json.dumps(v): no indent.
func Encode(v any) ([]byte, error) { return encode(v, -1) }

// EncodeIndent is json.dumps(v, indent=n) for n >= 0.
func EncodeIndent(v any, n int) ([]byte, error) {
	if n < 0 {
		return nil, errors.New("pyjson: indent below 0")
	}
	return encode(v, n)
}

type encoder struct {
	b      strings.Builder
	indent int // -1: none
}

func encode(v any, indent int) ([]byte, error) {
	e := &encoder{indent: indent}
	if err := e.value(v, 0); err != nil {
		return nil, err
	}
	return []byte(e.b.String()), nil
}

func (e *encoder) value(v any, depth int) error {
	if depth > maxDepth {
		return errors.New("pyjson: nested too deep")
	}
	switch x := v.(type) {
	case nil:
		e.b.WriteString("null")
	case bool:
		e.b.WriteString(strconv.FormatBool(x))
	case string:
		return e.str(x)
	case int:
		e.b.WriteString(strconv.Itoa(x))
	case int64:
		e.b.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		e.b.WriteString(strconv.FormatUint(x, 10))
	case float64:
		s, err := Float(x)
		if err != nil {
			return err
		}
		e.b.WriteString(s)
	case Object:
		return e.object(x, depth)
	case []any:
		return e.array(x, depth)
	default:
		return fmt.Errorf("pyjson: a value of type %T has no Python form here", v)
	}
	return nil
}

func (e *encoder) object(o Object, depth int) error {
	if len(o) == 0 {
		e.b.WriteString("{}")
		return nil
	}
	e.b.WriteByte('{')
	seen := make(map[string]bool, len(o))
	for i, m := range o {
		if seen[m.Key] {
			return errors.New("pyjson: a key given twice (a Python dict holds each key once)")
		}
		seen[m.Key] = true
		e.separator(i, depth+1)
		if err := e.str(m.Key); err != nil {
			return err
		}
		e.b.WriteString(": ")
		if err := e.value(m.Value, depth+1); err != nil {
			return err
		}
	}
	e.closing(depth)
	e.b.WriteByte('}')
	return nil
}

func (e *encoder) array(a []any, depth int) error {
	if len(a) == 0 {
		e.b.WriteString("[]")
		return nil
	}
	e.b.WriteByte('[')
	for i, v := range a {
		e.separator(i, depth+1)
		if err := e.value(v, depth+1); err != nil {
			return err
		}
	}
	e.closing(depth)
	e.b.WriteByte(']')
	return nil
}

// separator is written before item i of a container at the given level.
func (e *encoder) separator(i, level int) {
	if e.indent < 0 {
		if i > 0 {
			e.b.WriteString(", ")
		}
		return
	}
	if i > 0 {
		e.b.WriteByte(',')
	}
	e.b.WriteByte('\n')
	e.b.WriteString(strings.Repeat(" ", e.indent*level))
}

// closing is written before the closing bracket of a non-empty container.
func (e *encoder) closing(level int) {
	if e.indent >= 0 {
		e.b.WriteByte('\n')
		e.b.WriteString(strings.Repeat(" ", e.indent*level))
	}
}

// str writes s as ensure_ascii does.
func (e *encoder) str(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("pyjson: a string that is not UTF-8")
	}
	e.b.WriteByte('"')
	for _, r := range s {
		e.char(r)
	}
	e.b.WriteByte('"')
	return nil
}

func (e *encoder) char(r rune) {
	switch r {
	case '"':
		e.b.WriteString(`\"`)
	case '\\':
		e.b.WriteString(`\\`)
	case '\b':
		e.b.WriteString(`\b`)
	case '\f':
		e.b.WriteString(`\f`)
	case '\n':
		e.b.WriteString(`\n`)
	case '\r':
		e.b.WriteString(`\r`)
	case '\t':
		e.b.WriteString(`\t`)
	default:
		e.other(r)
	}
}

func (e *encoder) other(r rune) {
	switch {
	case r >= 0x20 && r < 0x7f:
		e.b.WriteRune(r)
	case r < 0x10000:
		fmt.Fprintf(&e.b, `\u%04x`, r)
	default:
		r -= 0x10000
		fmt.Fprintf(&e.b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
	}
}

// Float is Python's repr of a float, refused for NaN and the infinities.
func Float(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", errors.New("pyjson: NaN and the infinities are not JSON")
	}
	exp := strconv.FormatFloat(f, 'e', -1, 64) // shortest digits, "d.ddde±XX"
	at := strings.LastIndexByte(exp, 'e')
	e10, err := strconv.Atoi(exp[at+1:])
	if err != nil {
		return "", err
	}
	if e10 < -4 || e10 >= 16 {
		return exp, nil
	}
	fixed := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsRune(fixed, '.') {
		fixed += ".0"
	}
	return fixed, nil
}
