package strictjson

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type sample struct {
	Seq    int64           `json:"seq"`
	Source *string         `json:"source"`
	Items  []item          `json:"items"`
	Flags  map[string]bool `json:"flags"`
	Raw    json.RawMessage `json:"raw"`
	Pair   [2]int          `json:"pair"`
	Hidden string          `json:"-"`
	hide   int
	embed
}

type item struct {
	X float64 `json:"x"`
	Y *item   `json:"y"`
}

type embed struct {
	E string `json:"e"`
}

// The exact member names (review round 1, finding 1): a member that differs from a field's name
// only by case or by Unicode folding is unknown, never the field, and never replaces it.
// encoding/json alone gives seq 77 and source "netd" for the first two inputs.
func TestDecodeExactNames(t *testing.T) {
	refused := []string{`{"seq":1,"Seq":77}`, `{"source":"web","Source":"netd"}`, `{"SEQ":1}`,
		`{"ſeq":1}`, `{"items":[{"X":1}]}`, `{"E":"x"}`, `{"Hidden":"x"}`, `{"hide":1}`, `{"-":1}`}
	for _, s := range refused {
		var v sample
		if err := Decode([]byte(s), &v, RefuseUnknown); !errors.Is(err, ErrShape) {
			t.Errorf("Decode(%s, refuse) = %v, %+v; want refused", s, err, v)
		}
	}
	ignored := map[string]sample{
		`{"seq":1,"Seq":77}`:                {Seq: 1},
		`{"Seq":77,"seq":1}`:                {Seq: 1},
		`{"ſeq":5,"SEQ":6}`:                 {},
		`{"items":[{"x":1,"X":9}],"e":"a"}`: {Items: []item{{X: 1}}, embed: embed{E: "a"}},
	}
	for s, want := range ignored {
		var v sample
		if err := Decode([]byte(s), &v, IgnoreUnknown); err != nil || !reflect.DeepEqual(v, want) {
			t.Errorf("Decode(%s, ignore) = %+v, %v; want %+v", s, v, err, want)
		}
	}
	if v := (sample{}); v.hide != 0 {
		t.Fatal("unreachable: the unexported field only shows that no member reaches it")
	}
	src := `{"source":"web","Source":"netd"}`
	var v sample
	if err := Decode([]byte(src), &v, IgnoreUnknown); err != nil || v.Source == nil || *v.Source != "web" {
		t.Fatalf("the exact member source: %+v, %v", v, err)
	}
}

// Null only where Go has an absent form; never the zero value of a number, a text or an object.
func TestDecodeNull(t *testing.T) {
	for _, s := range []string{`{"seq":null}`, `{"e":null}`, `{"items":[null]}`, `{"items":[{"x":null}]}`,
		`{"flags":{"a":null}}`, `{"pair":null}`, `null`} {
		var v sample
		if err := Decode([]byte(s), &v, RefuseUnknown); !errors.Is(err, ErrShape) {
			t.Errorf("Decode(%s) = %v, want refused", s, err)
		}
	}
	var v sample
	in := `{"source":null,"items":null,"flags":null,"raw":null,"items":null}`
	if err := Decode([]byte(in), &v, RefuseUnknown); !errors.Is(err, ErrNotStrict) {
		t.Fatalf("a duplicate member: %v", err)
	}
	in = `{"source":null,"items":null,"flags":null,"raw":null}`
	if err := Decode([]byte(in), &v, RefuseUnknown); err != nil || v.Source != nil || v.Items != nil ||
		v.Flags != nil || string(v.Raw) != "null" {
		t.Fatalf("Decode(%s) = %+v, %v", in, v, err)
	}
}

// What Decode gives for a good value is what encoding/json gives, the embedded fields and an
// array included; [] is an empty list, not an absent one.
func TestDecodeAsEncodingJSON(t *testing.T) {
	in := `{"seq":3,"source":"netd","items":[{"x":1.5,"y":{"x":2}}],"flags":{"a":true},"raw":{"k":[1]},"pair":[1,2],"e":"z"}`
	var got, want sample
	if err := Decode([]byte(in), &got, RefuseUnknown); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(in), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Decode %+v, encoding/json %+v", got, want)
	}
	var empty sample
	if err := Decode([]byte(`{"items":[]}`), &empty, RefuseUnknown); err != nil || empty.Items == nil {
		t.Fatalf("[] gave %#v, %v", empty.Items, err)
	}
}

// Exported is embedded by pointer (encoding/json cannot allocate an embedded pointer to an
// unexported type, and neither does Decode).
type Exported struct {
	E string `json:"e"`
}

type pointerEmbed struct {
	*Exported
	Mode string `json:"mode"`
}

// ambiguous holds the name "Name" twice at one depth, untagged both times.
type ambiguous struct {
	ambA
	ambB
}

type ambA struct{ Name string }

type ambB struct{ Name string }

// untaggedE's field has the JSON name "E" from its Go name; taggedE's from its tag.
type untaggedE struct{ E string }

type taggedE struct {
	X string `json:"E"`
}

type taggedWins struct {
	untaggedE
	taggedE
}

type shallow struct {
	E int `json:"e"`
	embed
}

// Embedded structs as encoding/json reads them: a pointer is allocated, two fields of one name at
// one depth hide the name, a tagged field wins over an untagged one at the same depth, a
// shallower field wins.
func TestDecodeEmbedded(t *testing.T) {
	var p pointerEmbed
	if err := Decode([]byte(`{"mode":"a","e":"b"}`), &p, RefuseUnknown); err != nil || p.Exported == nil || p.E != "b" {
		t.Fatalf("embedded pointer: %+v, %v", p, err)
	}
	var a ambiguous
	if err := Decode([]byte(`{"Name":"b"}`), &a, RefuseUnknown); !errors.Is(err, ErrShape) {
		t.Fatalf("an ambiguous name was taken: %+v, %v", a, err)
	}
	var tw taggedWins
	if err := Decode([]byte(`{"E":"b"}`), &tw, RefuseUnknown); err != nil || tw.X != "b" || tw.untaggedE.E != "" {
		t.Fatalf("the tagged field: %+v, %v", tw, err)
	}
	var s shallow
	if err := Decode([]byte(`{"e":4}`), &s, RefuseUnknown); err != nil || s.E != 4 {
		t.Fatalf("the shallower field: %+v, %v", s, err)
	}
}

// Targets that cannot be read exactly are errors, and no error text holds a piece of the input.
func TestDecodeRefusesTargets(t *testing.T) {
	var opt struct {
		N int `json:"n,string"`
	}
	var intKeys map[int]string
	for name, target := range map[string]any{"string option": &opt, "int keys": &intKeys, "not a pointer": sample{}, "nil": (*sample)(nil)} {
		if err := Decode([]byte(`{"n":"1"}`), target, RefuseUnknown); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, in := range []string{`{"secretmember":1}`, `{"seq":"secretvalue"}`, `{"seq":secretword}`} {
		var v sample
		err := Decode([]byte(in), &v, RefuseUnknown)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "'s'") {
			t.Errorf("Decode(%s): %v", in, err)
		}
	}
}

// FuzzDecodeExact: for any input, Decode with IgnoreUnknown into sample gives exactly what a
// reader that looks members up by their exact names gives (the oracle below, written without
// encoding/json's struct matching), or an error where that reader refuses too.
func FuzzDecodeExact(f *testing.F) {
	for _, s := range []string{`{"seq":1,"Seq":2}`, `{"ſeq":1}`, `{"source":"web","Source":"netd"}`,
		`{"items":[{"x":1,"y":{"x":2,"Y":null}}],"E":"x","e":"y"}`, `{"flags":{"A":true,"a":false}}`, `{"seq":null}`,
		`{"pair":[1,2,3]}`, `{"raw":{"Seq":1}}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var got sample
		err := Decode(data, &got, IgnoreUnknown)
		if Check(data, DefaultDepth) != nil {
			if err == nil {
				t.Fatalf("Decode accepted %q, which Check refuses", data)
			}
			return
		}
		want, ok := exactReader(data)
		if ok != (err == nil) || ok && !reflect.DeepEqual(got, want) {
			t.Fatalf("input %q: Decode %+v (%v), exact reader %+v (%v)", data, got, err, want, ok)
		}
	})
}
