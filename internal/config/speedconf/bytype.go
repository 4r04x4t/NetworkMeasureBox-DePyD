package speedconf

import (
	"bytes"
	"encoding/json"
	"slices"

	"nmb/internal/config/schema"
	"nmb/internal/statefile/strictjson"
)

// The json:by_type value of [data_cap] by_type (F-04a 3.5.23): one line of JSON, an object whose
// members are connection types of [isp] connection_type and whose values are whole numbers
// 1..100000000 (MB), at most 8 members.
const (
	byTypeMaxEntries = 8
	byTypeMin        = 1
	byTypeMax        = 100_000_000
	byTypeDepth      = 2
)

// byTypeApply sets by_type, its member names checked against the connection types.
func byTypeApply(allowed []string) func(*Settings, string, schema.Key) (int, error) {
	return func(s *Settings, text string, _ schema.Key) (int, error) {
		m, err := parseByType([]byte(text), allowed)
		if err == nil {
			s.DataCap.ByType = m
		}
		return 0, err
	}
}

// parseByType checks and reads the object.
func parseByType(data []byte, allowed []string) (map[string]int64, error) {
	if err := strictjson.Check(data, byTypeDepth); err != nil {
		return nil, codeType
	}
	var raw map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil, codeType
	}
	if len(raw) > byTypeMaxEntries {
		return nil, codeItems
	}
	out := make(map[string]int64, len(raw))
	for name, v := range raw {
		if !slices.Contains(allowed, name) {
			return nil, codeEnum
		}
		num, isNum := v.(json.Number)
		if !isNum {
			return nil, codeType
		}
		n, err := num.Int64()
		if err != nil || !allDigits(num.String()) {
			return nil, codeType
		}
		if n < byTypeMin || n > byTypeMax {
			return nil, codeRange
		}
		out[name] = n
	}
	return out, nil
}
