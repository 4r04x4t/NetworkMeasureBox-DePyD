package migrate

import (
	"encoding/json"
	"strings"
)

// maxRawBytes bounds the raw_json the passes decode (F-04b: one JSON object of at most 1 MiB).
const maxRawBytes = 1 << 20

// jsonSpace is the whitespace JSON allows around a value (RFC 8259 section 2).
const jsonSpace = " \t\n\r"

// rawJSON is the decoded raw_json of a row: Python's _raw() (corrections.py, function _raw)
// gives {} for anything that is not one JSON object.
type rawJSON map[string]any

func decodeRaw(v Value) rawJSON {
	if v.K != Text || len(v.S) > maxRawBytes {
		return rawJSON{}
	}
	var m map[string]any
	s := pyConstants(v.S)
	dec := json.NewDecoder(strings.NewReader(s))
	if err := dec.Decode(&m); err != nil || m == nil {
		return rawJSON{}
	}
	if strings.TrimLeft(s[dec.InputOffset():], jsonSpace) != "" {
		return rawJSON{} // json.loads refuses text after the object ("Extra data")
	}
	return m
}

// pyConstants turns the bare NaN, Infinity and -Infinity that Python's json.dumps writes and
// json.loads reads into null, outside strings. No rule tells such a value from null: each one
// asks only whether the key is there or whether it equals a text or 15.0, which NaN and the
// infinities never do. A misplaced token stays invalid, as in Python (1NaN reads 1null).
func pyConstants(s string) string {
	var b strings.Builder
	inStr, esc := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inStr:
			inStr, esc = inStr && (esc || ch != '"'), !esc && ch == '\\'
		case ch == '"':
			inStr = true
		default:
			if n := pyConstantLen(s[i:]); n > 0 {
				b.WriteString("null")
				i += n - 1
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func pyConstantLen(s string) int {
	for _, c := range []string{"NaN", "Infinity", "-Infinity"} {
		if strings.HasPrefix(s, c) {
			return len(c)
		}
	}
	return 0
}

func (r rawJSON) has(k string) bool { _, ok := r[k]; return ok }

// strIs is Python's raw.get(k) == s.
func (r rawJSON) strIs(k, s string) bool {
	v, ok := r[k].(string)
	return ok && v == s
}

// numIs is Python's raw.get(k) == f for a JSON number (int or float in Python; never a bool).
func (r rawJSON) numIs(k string, f float64) bool {
	v, ok := r[k].(float64)
	return ok && v == f
}
