package specjson

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
	"nmb/tests/golden/goldenfile"
)

func TestMain(m *testing.M) { host.Main(m) }

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

// T-FMT-2: the I-JSON refusals of F-04.md 1.3 point 1, each with its own code.
func TestDecodeRefusals(t *testing.T) {
	for _, c := range []struct {
		name, in, code string
	}{
		{"duplicate member", `{"a": 1, "a": 2}`, CodeDuplicate},
		{"duplicate after escape", "{\"a\": 1, \"\\u0061\": 2}", CodeDuplicate},
		{"lone high surrogate", `{"a": "\ud800"}`, CodeSurrogate},
		{"lone low surrogate", `{"a": "\udc00x"}`, CodeSurrogate},
		{"high then not low", "{\"a\": \"\\ud800\\u0041\"}", CodeSurrogate},
		{"integer above 2^53-1", `{"a": 9007199254740992}`, CodeInteger},
		{"integer below -(2^53-1)", `{"a": -9007199254740992}`, CodeInteger},
		{"integer value as float", `{"a": 1e16}`, CodeInteger},
		{"NaN", `{"a": NaN}`, CodeNumber},
		{"Infinity", `{"a": Infinity}`, CodeNumber},
		{"minus Infinity", `{"a": -Infinity}`, CodeNumber},
		{"overflow", `{"a": 1e400}`, CodeNumber},
		{"leading plus", `{"a": +1}`, CodeNumber},
		{"BOM", "\xef\xbb\xbf{}", CodeBOM},
		{"not NFC: decomposed e acute", "{\"a\": \"Cafe\U00000301\"}", CodeNFC},
		{"not NFC: Kelvin sign", "{\"a\": \"5 \U0000212A\"}", CodeNFC},
		{"not NFC: Hangul vowel jamo", "{\"a\": \"\U00001100\U00001161\"}", CodeNFC},
		{"not NFC in a member name", "{\"e\U00000301\": 1}", CodeNFC},
		{"invalid UTF-8", "{\"a\": \"\xff\"}", CodeUTF8},
		{"raw control character", "{\"a\": \"x\ty\"}", CodeSyntax},
		{"trailing comma", `{"a": 1,}`, CodeSyntax},
		{"leading zero", `{"a": 01}`, CodeSyntax},
		{"data after the value", `{} {}`, CodeSyntax},
		{"unknown escape", `{"a": "\x"}`, CodeSyntax},
		{"single quotes", `{'a': 1}`, CodeSyntax},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Decode([]byte(c.in), DefaultLimits())
			if got := code(err); got != c.code {
				t.Fatalf("Decode(%q): code %q, want %q", c.in, got, c.code)
			}
		})
	}
}

func TestDecodeLimits(t *testing.T) {
	deep := strings.Repeat("[", 4) + strings.Repeat("]", 4)
	if _, err := Decode([]byte(deep), Limits{MaxBytes: 100, MaxDepth: 4}); err != nil {
		t.Fatalf("depth 4 at limit 4: %v", err)
	}
	deeper := strings.Repeat("[", 5) + strings.Repeat("]", 5)
	if got := code(func() error { _, err := Decode([]byte(deeper), Limits{MaxBytes: 100, MaxDepth: 4}); return err }()); got != CodeDepth {
		t.Fatalf("depth 5 at limit 4: %q, want %q", got, CodeDepth)
	}
	// Objects have the same limit as arrays: it is the one bound on the recursion of the decoder
	// and of every walk over a decoded value.
	objects := func(n int) string { return strings.Repeat(`{"a": `, n-1) + "{}" + strings.Repeat("}", n-1) }
	if _, err := Decode([]byte(objects(4)), Limits{MaxBytes: 100, MaxDepth: 4}); err != nil {
		t.Fatalf("object depth 4 at limit 4: %v", err)
	}
	if got := code(func() error { _, err := Decode([]byte(objects(5)), Limits{MaxBytes: 100, MaxDepth: 4}); return err }()); got != CodeDepth {
		t.Fatalf("object depth 5 at limit 4: %q, want %q", got, CodeDepth)
	}
	mixed := `{"a": [{"b": [{}]}]}`
	if got := code(func() error { _, err := Decode([]byte(mixed), Limits{MaxBytes: 100, MaxDepth: 4}); return err }()); got != CodeDepth {
		t.Fatalf("objects and arrays of depth 5 at limit 4: %q, want %q", got, CodeDepth)
	}
	if _, err := Decode([]byte(`{"a": "0123456789"}`), Limits{MaxBytes: 10, MaxDepth: 4}); code(err) != CodeSize {
		t.Fatalf("size: %v", err)
	}
}

func TestDecodeKeepsOrderAndPositions(t *testing.T) {
	v, err := Decode([]byte("{\n  \"b\": 1,\n  \"a\": [true, null, \"x\"]\n}\n"), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if v.Members[0].Name != "b" || v.Members[1].Name != "a" {
		t.Fatalf("members out of file order: %+v", v.Members)
	}
	a := v.Get("a")
	if a.Pos != (Pos{Line: 3, Col: 8}) || a.Items[2].Text() != "x" {
		t.Fatalf("value a at %+v, items %+v", a.Pos, a.Items)
	}
	if _, err := Decode([]byte("{\"a\":\n  01}"), DefaultLimits()); err == nil || !strings.HasPrefix(err.Error(), "2:3:") {
		t.Fatalf("error position: %v", err)
	}
}

func TestDecodeAccepts(t *testing.T) {
	for _, in := range []string{
		"{\"a\": \"\\ud83d\\ude00\"}",                 // a surrogate pair is one rune
		"{\"a\": \"\U00002764\U0000FE0F\"}",           // variation selector: class 0, composes with nothing
		"{\"a\": \"\U000000e9\U00000151\U00000439\"}", // precomposed letters of the 11 languages
		`{"a": 9007199254740991, "b": -0}`,            // the integer limit itself
		`{"a": 1.5e-7, "b": 0.1}`,
	} {
		if _, err := Decode([]byte(in), DefaultLimits()); err != nil {
			t.Errorf("Decode(%q): %v", in, err)
		}
	}
}

// The number form is the one of F-05's case files (ADAPTER_PROTOCOL.md, Numbers), so the
// repository has one spelling of a number; only the integer limit differs (2^53 − 1 here,
// F-04.md 1.3 point 1).
func TestNumberFormMatchesCaseFiles(t *testing.T) {
	for _, in := range []string{"1.0", "-0", "0.1", "1e-7", "1.5e300", "123.456", "1e21", "-2.5e-6", "9007199254740991"} {
		v, err := Decode([]byte(in), DefaultLimits())
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		tree, err := goldenfile.ParseTree([]byte(in))
		if err != nil {
			t.Fatalf("goldenfile %s: %v", in, err)
		}
		if got, want := v.Str, string(tree.(interface{ String() string }).String()); got != want {
			t.Errorf("%s: canonical %q, case files write %q", in, got, want)
		}
	}
}

// Key is the same text exactly for the values Equal holds for: numbers by their canonical text,
// objects whatever their member order, and no two different values share a key.
func TestKeyMatchesEqual(t *testing.T) {
	texts := []string{
		`null`, `true`, `false`, `0`, `1`, `1.0`, `-0`, `1e2`, `100`, `"1"`, `""`, `"a"`, `"a:"`, `"1:a"`,
		`[]`, `[1]`, `[1, 2]`, `[2, 1]`, `[[1], 2]`, `[[1, 2]]`, `["a", "b"]`, `["a\"b"]`, `{}`, `{"a": 1}`,
		`{"a": 1, "b": 2}`, `{"b": 2, "a": 1}`, `{"a": [1]}`, `{"a": {"b": 1}}`, `{"ab": 1}`, `{"a": "b1"}`,
		`[null, true]`, `["n", "true"]`, `[{"a": 1}, {"a": 1}]`,
	}
	var vals []*Value
	for _, s := range texts {
		v, err := Decode([]byte(s), DefaultLimits())
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		vals = append(vals, v)
	}
	for i, a := range vals {
		for j, b := range vals {
			if eq, same := Equal(a, b), Key(a) == Key(b); eq != same {
				t.Errorf("%s and %s: Equal %v, same key %v (%q, %q)", texts[i], texts[j], eq, same, Key(a), Key(b))
			}
		}
	}
}

// An object of many members is found by name through its index: a million lookups in an object
// of 100,000 members end at once (a walk over the members took minutes for that, which is what
// made x-order, required and property checks quadratic in an object's size).
func TestGetLargeObject(t *testing.T) {
	var b strings.Builder
	b.WriteString("{")
	for i := range 100000 {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, `"m%d": %d`, i, i)
	}
	b.WriteString("}")
	v, err := Decode([]byte(b.String()), Limits{MaxBytes: 4 << 20, MaxDepth: 4})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1, 500, 99999} {
		if got := v.Get(fmt.Sprintf("m%d", i)); got == nil || got.Int != int64(i) {
			t.Fatalf("member m%d: %+v", i, got)
		}
	}
	if v.Get("m100000") != nil || v.Has("") {
		t.Fatal("a missing member found")
	}
	done := make(chan bool, 1)
	go func() {
		found := true
		for range 1000000 {
			found = found && v.Has("m99999")
		}
		done <- found
	}()
	hung := tier.RealDeadline(t, 60*time.Second)
	select {
	case found := <-done:
		if !found {
			t.Fatal("member not found")
		}
	case <-hung.Done():
		t.Fatal("a million lookups by name did not end in 60 s: Get walks the members")
	}
}
