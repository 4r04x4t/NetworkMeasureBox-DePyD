package strictjson

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// The strict profile of F-04.md 1.3 point 1 for input from other processes and files.
func TestCheck(t *testing.T) {
	ok := []string{`{}`, `[]`, `1`, `"x"`, `null`, `{"a":{"a":1}}`, `[{"a":1},{"a":1}]`, `{"n":9007199254740991}`,
		`{"n":-9007199254740991}`, `{"f":1e300}`, `{"f":1.5}`, " {\"a\" : [1, 2] } \n", `{"a":"é"}`,
		`"\ud83d\ude00"`, `"\\ud800"`, `"a\n\u0041"`}
	bad := []string{``, ` `, `{`, `{"a":1,"a":2}`, `{"a":{"b":1,"b":1}}`, `[{"a":1,"a":1}]`, `{"n":9007199254740992}`,
		`{"n":-9007199254740992}`, `{"n":123456789012345678901234567890}`, "{\"a\":\"\xff\"}", `{} {}`, `1 2`,
		`{"a":1}x`, strings.Repeat("[", DefaultDepth+1) + strings.Repeat("]", DefaultDepth+1), "\xef\xbb\xbf{}", `{a:1}`,
		`"\ud800"`, `"\udc00"`, `"\ud800\u0041"`, `"\ud800x"`, `["\ud83d"]`}
	for _, s := range ok {
		if err := Check([]byte(s), DefaultDepth); err != nil {
			t.Errorf("Check(%q) = %v, want accepted", s, err)
		}
	}
	for _, s := range bad {
		if err := Check([]byte(s), DefaultDepth); !errors.Is(err, ErrNotStrict) {
			t.Errorf("Check(%q) = %v, want refused", s, err)
		}
	}
	deep := strings.Repeat("[", DefaultDepth) + strings.Repeat("]", DefaultDepth)
	if err := Check([]byte(deep), DefaultDepth); err != nil {
		t.Errorf("nesting of exactly %d: %v", DefaultDepth, err)
	}
}

// FuzzStrictJSON: whatever Check accepts is valid JSON for encoding/json too (so a strict reader
// never sees another value than the decoder), and Check never panics.
func FuzzStrictJSON(f *testing.F) {
	for _, s := range []string{`{"a":1,"a":2}`, `[1,{"b":[{}]}]`, `{"n":9007199254740992}`, "\"\\ud800\"", `{"":0}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if Check(data, DefaultDepth) == nil && !json.Valid(data) {
			t.Fatalf("accepted %q, which encoding/json refuses", data)
		}
	})
}
