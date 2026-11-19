package specjson

import (
	"strings"
	"testing"
)

func mustDecode(t *testing.T, s string) *Value {
	t.Helper()
	v, err := Decode([]byte(s), DefaultLimits())
	if err != nil {
		t.Fatalf("Decode(%q): %v", s, err)
	}
	return v
}

// T-FMT-1 (writer part): every rule of F-04.md 1.3 point 2 on one planted value.
func TestCanonicalRules(t *testing.T) {
	in := "{\"z\": 1, \"a\": {\"y\": [1, 2], \"b\": \"q\\\"\\\\\\n\\t\\r\\u0001\\u00e9/\\u2028\"}," +
		" \"m\": [], \"n\": {}, \"f\": 1.50, \"g\": 1E-7, \"h\": -0.0, \"k\": [{\"x\": 1}]}"
	want := `{
  "a": {
    "b": "q\"\\\n\t\u000d\u0001é/` + " " + `",
    "y": [1, 2]
  },
  "f": 1.5,
  "g": 1e-07,
  "h": 0,
  "k": [
    {
      "x": 1
    }
  ],
  "m": [],
  "n": {},
  "z": 1
}
`
	got, err := Canonical(mustDecode(t, in), nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("canonical form:\n%s\nwant:\n%s", got, want)
	}
	again, err := Canonical(mustDecode(t, string(got)), nil)
	if err != nil || string(again) != string(got) {
		t.Fatalf("not idempotent: %v\n%s", err, again)
	}
}

// One-line scalar arrays: at most LineWidth columns with indent, name and trailing comma.
func TestCanonicalLineWidth(t *testing.T) {
	// `  "a": [` is 8 columns, `]` and `,` close the line.
	fits := `"` + strings.Repeat("x", LineWidth-8-1-1-2) + `"`
	v := mustDecode(t, `{"a": [`+fits+`], "b": 1}`)
	got, _ := Canonical(v, nil)
	if !strings.Contains(string(got), "\n  \"a\": ["+fits+"],\n") {
		t.Fatalf("a line of exactly %d columns was split:\n%s", LineWidth, got)
	}
	over := `"` + strings.Repeat("x", LineWidth-8-1-1-1) + `"`
	got, _ = Canonical(mustDecode(t, `{"a": [`+over+`], "b": 1}`), nil)
	if !strings.Contains(string(got), "\"a\": [\n    "+over+"\n  ],") {
		t.Fatalf("a line of %d columns stayed on one line:\n%s", LineWidth+1, got)
	}
	wide := `"` + strings.Repeat("é", LineWidth-8-1-1-2) + `"`
	got, _ = Canonical(mustDecode(t, `{"a": [`+wide+`], "b": 1}`), nil)
	if !strings.Contains(string(got), "[\""+strings.Repeat("é", LineWidth-12)+"\"],") {
		t.Fatalf("columns are counted in bytes, not characters:\n%s", got)
	}
}

func TestCanonicalHints(t *testing.T) {
	v := mustDecode(t, `{"rows": [{"id": "b", "n": 2}, {"id": "a", "n": 1}], "rec": {"b": 1, "a": 2, "c": 3}}`)
	hints := Hints{v.Get("rows"): {SortBy: "id"}, v.Get("rec"): {Order: []string{"c", "a", "b"}}}
	got, err := Canonical(v, hints)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"rec\": {\n    \"c\": 3,\n    \"a\": 2,\n    \"b\": 1\n  },\n  \"rows\": [\n    {\n      \"id\": \"a\",\n" +
		"      \"n\": 1\n    },\n    {\n      \"id\": \"b\",\n      \"n\": 2\n    }\n  ]\n}\n"
	if string(got) != want {
		t.Fatalf("hinted form:\n%s\nwant:\n%s", got, want)
	}
	byNumber := mustDecode(t, `[{"k": 10}, {"k": 9}, {"k": 9.5}]`)
	got, _ = Canonical(byNumber, Hints{byNumber: {SortBy: "k"}})
	if !strings.Contains(string(got), `"k": 9`+"\n") || strings.Index(string(got), "9.5") > strings.Index(string(got), "10") {
		t.Fatalf("numbers not sorted by value:\n%s", got)
	}
	for _, bad := range []string{`[{"k": 1}, {"j": 2}]`, `[{"k": 1}, {"k": "a"}]`} {
		v := mustDecode(t, bad)
		if _, err := Canonical(v, Hints{v: {SortBy: "k"}}); err == nil {
			t.Errorf("%s sorted by k: no error", bad)
		}
	}
	extra := mustDecode(t, `{"a": 1, "x": 2}`)
	if _, err := Canonical(extra, Hints{extra: {Order: []string{"a"}}}); err == nil {
		t.Error("a member outside x-order was written")
	}
}

func TestEqual(t *testing.T) {
	a := mustDecode(t, `{"x": [1.0, {"b": null, "a": true}], "y": "s"}`)
	b := mustDecode(t, `{"y": "s", "x": [1, {"a": true, "b": null}]}`)
	c := mustDecode(t, `{"y": "s", "x": [1, {"a": false, "b": null}]}`)
	if !Equal(a, b) || Equal(a, c) {
		t.Fatalf("Equal: a==b %v, a==c %v", Equal(a, b), Equal(a, c))
	}
	if Pointer("a/b", "c~d", "0") != "/a~1b/c~0d/0" {
		t.Fatalf("Pointer: %s", Pointer("a/b", "c~d", "0"))
	}
}

// Every file starts with $schema (F-04.md 1.3 point 3), also where $defs and $ref sort before it;
// nested members named $schema sort as any other.
func TestCanonicalSchemaFirst(t *testing.T) {
	v := mustDecode(t, `{"$ref": "x", "$defs": {"b": {"$schema": 1, "$defs": 2}}, "$schema": "meta/schema.schema.json"}`)
	got, _ := Canonical(v, nil)
	want := "{\n  \"$schema\": \"meta/schema.schema.json\",\n  \"$defs\": {\n    \"b\": {\n      \"$defs\": 2,\n" +
		"      \"$schema\": 1\n    }\n  },\n  \"$ref\": \"x\"\n}\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
