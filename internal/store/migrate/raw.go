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
	dec := json.NewDecoder(strings.NewReader(v.S))
	if err := dec.Decode(&m); err != nil || m == nil {
		return rawJSON{}
	}
	if strings.TrimLeft(v.S[dec.InputOffset():], jsonSpace) != "" {
		return rawJSON{} // json.loads refuses text after the object ("Extra data")
	}
	return m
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
