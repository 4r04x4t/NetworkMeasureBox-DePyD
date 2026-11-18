package strictjson

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// exactReader is the oracle of FuzzDecodeExact: it reads a sample by looking each member up by its
// exact name in encoding/json's generic values (maps keep the names as written), with the null
// rule of Decode, and without encoding/json's struct matching.
func exactReader(data []byte) (sample, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return sample{}, false
	}
	var out sample
	for k, raw := range m {
		if !oracleMember(&out, k, raw) {
			return sample{}, false
		}
	}
	return out, true
}

func oracleMember(out *sample, k string, raw json.RawMessage) bool {
	if k == "raw" {
		out.Raw = append(json.RawMessage(nil), raw...)
		return true
	}
	g, ok := generic(raw)
	if !ok {
		return false
	}
	switch k {
	case "seq":
		out.Seq, ok = intOf(g)
	case "source":
		if g != nil {
			s, isText := g.(string)
			out.Source, ok = &s, isText
		}
	case "items":
		out.Items, ok = itemsOf(g)
	case "flags":
		out.Flags, ok = flagsOf(g)
	case "pair":
		out.Pair, ok = pairOf(g)
	case "e":
		out.E, ok = g.(string)
	}
	return ok
}

func generic(raw json.RawMessage) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	return v, dec.Decode(&v) == nil
}

func intOf(g any) (int64, bool) {
	n, ok := g.(json.Number)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	return v, err == nil
}

func itemsOf(g any) ([]item, bool) {
	if g == nil {
		return nil, true
	}
	list, ok := g.([]any)
	if !ok {
		return nil, false
	}
	out := make([]item, len(list))
	for i, e := range list {
		if out[i], ok = itemOf(e); !ok {
			return nil, false
		}
	}
	return out, true
}

func itemOf(g any) (item, bool) {
	m, ok := g.(map[string]any)
	if !ok {
		return item{}, false
	}
	var it item
	if x, has := m["x"]; has {
		n, isNum := x.(json.Number)
		f, err := strconv.ParseFloat(string(n), 64)
		if !isNum || err != nil {
			return item{}, false
		}
		it.X = f
	}
	if y, has := m["y"]; has && y != nil {
		inner, ok := itemOf(y)
		if !ok {
			return item{}, false
		}
		it.Y = &inner
	}
	return it, true
}

func flagsOf(g any) (map[string]bool, bool) {
	if g == nil {
		return nil, true
	}
	m, ok := g.(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]bool, len(m))
	for k, v := range m {
		b, isBool := v.(bool)
		if !isBool {
			return nil, false
		}
		out[k] = b
	}
	return out, true
}

func pairOf(g any) ([2]int, bool) {
	var out [2]int
	list, ok := g.([]any)
	if !ok {
		return out, false
	}
	for i := 0; i < len(out) && i < len(list); i++ {
		n, ok := intOf(list[i])
		if !ok {
			return out, false
		}
		out[i] = int(n)
	}
	return out, true
}
