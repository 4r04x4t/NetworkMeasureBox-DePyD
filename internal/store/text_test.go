package store

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFreeText(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb\nc":              "a\tb\nc",
		"a\x00b\rc\x7f":        "a�b",
		"\x00\x01":             "�",
		"a\u0085\u009fb":       "a�",
		"\xffok":               "�ok",
		"ééééé":                "éé",
		strings.Repeat("x", 9): "xxxxx",
	} {
		if got := FreeText(in, 5); got != want {
			t.Errorf("FreeText(%q) = %q, want %q", in, got, want)
		}
	}
}

func FuzzTextLimit(f *testing.F) {
	f.Add("hello\x00\xff", 4)
	f.Fuzz(func(t *testing.T, s string, limit int) {
		if limit < 0 || limit > 4096 {
			return
		}
		got := FreeText(s, limit)
		if len(got) > limit || !utf8.ValidString(got) {
			t.Fatalf("FreeText(%q, %d) = %q", s, limit, got)
		}
		for _, r := range got {
			if r < 0x20 && r != '\t' && r != '\n' || r >= 0x7f && r <= 0x9f {
				t.Fatalf("control character in %q", got)
			}
		}
	})
}

func FuzzRawJSON(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":9007199254740993}`, `[1]`, ` {"a":1} `, `{"a":NaN}`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if JSONObject(b, MaxRawJSON) == nil && !strings.HasPrefix(strings.TrimLeft(string(b), " \t\r\n"), "{") {
			t.Fatalf("accepted a non-object %q", b)
		}
	})
}

func FuzzKVValue(f *testing.F) {
	for _, s := range []string{"2026-12-03|12.5", "2026-02-30|1.0", "x|1", "2026-12-03|-1", "2026-12-03|1e3"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := DecodeDataUsed(s)
		if err != nil {
			return
		}
		enc, err := EncodeDataUsed(d)
		if err != nil {
			t.Fatalf("decoded %q but cannot encode %+v: %v", s, d, err)
		}
		if d2, err := DecodeDataUsed(enc); err != nil || d2.Date != d.Date {
			t.Fatalf("round trip of %q: %q %v", s, enc, err)
		}
	})
}
