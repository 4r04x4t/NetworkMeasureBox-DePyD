package specjson

import (
	"bytes"
	"testing"
)

// FuzzDecode: the decoder never panics, stays within its limits (the real spec_depth), and
// whatever it accepts writes to one canonical form that reads back to the same value, with the
// same Key, and writes to the same bytes.
func FuzzDecode(f *testing.F) {
	for _, s := range []string{
		`{"$schema": "meta/kinds.schema.json", "format": 1, "kinds": []}`,
		"{\"a\": [1, 2.5, -0, 1e-7, true, null, \"x\\u00e9\\ud83d\\ude00\"], \"b\": {\"c\": {}}}",
		`[[[[[]]]]]`, `{"a": {"b": {"c": [{"d": {}}]}}}`, "\"\\ud800\"", `{"a": 1, "a": 2}`, "\xef\xbb\xbf{}", `9007199254740992`, `1e400`,
	} {
		f.Add([]byte(s))
	}
	lim := Limits{MaxBytes: 1 << 16, MaxDepth: DefaultLimits().MaxDepth}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := Decode(data, lim)
		if err != nil {
			return
		}
		out, err := Canonical(v, nil)
		if err != nil {
			t.Fatalf("canonical form of an accepted value: %v", err)
		}
		back, err := Decode(out, Limits{MaxBytes: 1 << 20, MaxDepth: lim.MaxDepth})
		if err != nil {
			t.Fatalf("canonical form does not read back: %v\n%s", err, out)
		}
		if !Equal(v, back) || Key(v) != Key(back) {
			t.Fatalf("value changed by the canonical form:\n%s", out)
		}
		again, _ := Canonical(back, nil)
		if !bytes.Equal(out, again) {
			t.Fatalf("canonical form not stable:\n%s\n%s", out, again)
		}
	})
}
