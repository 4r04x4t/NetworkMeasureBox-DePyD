package schema

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/tools/speccheck/specjson"
)

// boundedTime is far above what the linear work below takes on the slowest run of the gate (arm
// v7 under QEMU user mode, or the race detector), and far below what work quadratic in the input
// takes (minutes for these sizes, measured by the verifiers of round 1).
const boundedTime = 60 * time.Second

// within runs work and fails the test when it does not end in boundedTime.
func within(t *testing.T, what string, work func()) {
	t.Helper()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		work()
	}()
	select {
	case <-done:
		t.Logf("%s: %v", what, time.Since(start).Round(time.Millisecond))
	case <-time.After(boundedTime):
		t.Fatalf("%s did not end in %v: work that grows faster than its input", what, boundedTime)
	}
}

// bigLimits let the tests build values larger than spec_file_max, so the cost of each check is
// measured on its own (the size limit is the decoder's, TestDecodeLimits).
var bigLimits = specjson.Limits{MaxBytes: 16 << 20, MaxDepth: 32}

func ints(n int) string {
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprint(&b, i)
	}
	return b.String()
}

// Hostile but well-formed input does work that grows with its size, not with its square: an
// enum of 200,000 values, a uniqueItems array of 200,000 items, x-order and required over 60,000
// properties, and an object of 60,000 members against that required list (QB 7, brief F-07 7).
func TestLinearWork(t *testing.T) {
	enum, err := specjson.Decode([]byte(schemaDoc(`{"type": "integer", "enum": [`+ints(200000)+`]}`)), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	s := setOf(t, nil)
	s.docs["spec/e.json"] = enum
	within(t, "enum of 200,000 values", func() { _ = s.CheckSchemas() })
	// 20,000 lookups: a membership test that scans the enum (4e9 comparisons) cannot end in
	// boundedTime, one through the enum's set takes well under a second (review round 2 minor).
	within(t, "a value against that enum, 20,000 times", func() {
		for range 20000 {
			_ = s.Validate("spec/x.json", decode(t, `199999`), "spec/e.json")
		}
	})

	s = setOf(t, map[string]string{"spec/u.json": schemaDoc(`{"type": "array", "uniqueItems": true, "items": {"type": "integer"}}`)})
	data, err := specjson.Decode([]byte(`[`+ints(200000)+`, 7]`), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	within(t, "uniqueItems over 200,000 items", func() {
		r := s.Validate("spec/x.json", data, "spec/u.json")
		if got := codes(r.Findings); !slices.Equal(got, []string{CodeUnique}) || len(r.Findings) != 1 {
			t.Errorf("findings %v (%d), want one %s", got, len(r.Findings), CodeUnique)
		}
	})

	var props, names, members []string
	for i := range 60000 {
		props = append(props, fmt.Sprintf(`"p%d": {"type": "integer"}`, i))
		names = append(names, fmt.Sprintf(`"p%d"`, i))
		members = append(members, fmt.Sprintf(`"p%d": %d`, i, i))
	}
	wide, err := specjson.Decode([]byte(schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {`+
		strings.Join(props, ", ")+`}, "required": [`+strings.Join(names, ", ")+`], "x-order": [`+strings.Join(names, ", ")+`]}`)), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	s = setOf(t, nil)
	s.docs["spec/w.json"] = wide
	within(t, "x-order and required over 60,000 properties", func() { _ = s.CheckSchemas() })
	obj, err := specjson.Decode([]byte(`{`+strings.Join(members, ", ")+`}`), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	within(t, "an object of 60,000 members against required", func() {
		if r := s.Validate("spec/x.json", obj, "spec/w.json"); len(r.Findings) != 0 {
			t.Errorf("findings: %v", codes(r.Findings))
		}
	})
}

// An object that lacks many required members gives a bounded number of findings: the first
// ones by name and a count of the rest.
func TestRequiredFindingsBounded(t *testing.T) {
	var props, names []string
	for i := range 20 {
		props = append(props, fmt.Sprintf(`"p%02d": {"type": "integer"}`, i))
		names = append(names, fmt.Sprintf(`"p%02d"`, i))
	}
	s := setOf(t, map[string]string{"spec/w.json": schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {` +
		strings.Join(props, ", ") + `}, "required": [` + strings.Join(names, ", ") + `]}`)})
	r := s.Validate("spec/x.json", decode(t, `{"p00": 0, "p05": 5}`), "spec/w.json")
	if len(r.Findings) != maxMissingListed+1 || !strings.Contains(r.Findings[maxMissingListed].Msg, "10 more") {
		t.Fatalf("want %d named and one count of 10 more:\n%s", maxMissingListed, joined(r.Findings))
	}
	if !strings.Contains(r.Findings[0].Msg, `"p01"`) || strings.Contains(joined(r.Findings), `"p05"`) {
		t.Fatalf("named the wrong members:\n%s", joined(r.Findings))
	}
}

// A chain of bare references inside a cycle ends while the subset rules look for the member an
// array is sorted by (follow is bounded by ref_depth; without the bound this never returned).
func TestSortByFollowBounded(t *testing.T) {
	s := setOf(t, map[string]string{"spec/x.json": schemaDoc(`{"$defs": {"a": {"$ref": "spec/x.json#/$defs/b"},
	  "b": {"$ref": "spec/x.json#/$defs/a"}}, "type": "array", "x-sort-by": "id", "items": {"$ref": "spec/x.json#/$defs/a"}}`)})
	within(t, "x-sort-by through a cycle of references", func() {
		if got := codes(s.CheckSchemas()); !slices.Contains(got, CodeRefCycle) {
			t.Errorf("codes %v, want %s", got, CodeRefCycle)
		}
	})
}

// wideObject is an object schema with n integer properties p0 … p(n-1) and an x-order over them.
func wideObject(n int) string {
	var props, names []string
	for i := range n {
		props = append(props, fmt.Sprintf(`"p%d": {"type": "integer"}`, i))
		names = append(names, fmt.Sprintf(`"p%d"`, i))
	}
	return `{"type": "object", "additionalProperties": false, "properties": {` + strings.Join(props, ", ") +
		`}, "x-order": [` + strings.Join(names, ", ") + `]}`
}

// Work that depends on a schema's size is done once per list or document, not once per value it
// checks: validating and laying out 200 objects (each with a member, so the layout orders it)
// against an x-order of 5,000 names allocates no
// more per object than against one of 5 names, and so does following 200 references to a
// document with 2,000 top-level members. (Per object, the x-order names and their ranks were
// built again; for a hostile 1 MiB schema and data file that is gigabytes.)
func TestSchemaWorkOncePerList(t *testing.T) {
	const objects = 200
	data := decode(t, `[`+strings.TrimSuffix(strings.Repeat(`{"p0": 0}, `, objects), ", ")+`]`)
	allocs := func(n int) (float64, float64) {
		s := setOf(t, map[string]string{"spec/w.json": schemaDoc(`{"type": "array", "items": ` + wideObject(n) + `}`)})
		var hints specjson.Hints
		validate := testing.AllocsPerRun(5, func() { hints = s.Validate("spec/x.json", data, "spec/w.json").Hints })
		layout := testing.AllocsPerRun(5, func() { _, _ = specjson.Canonical(data, hints) })
		return validate, layout
	}
	nv, nl := allocs(5)
	wv, wl := allocs(5000)
	if wv-nv > objects || wl-nl > objects {
		t.Fatalf("allocations for %d objects: validate %.0f against %.0f, layout %.0f against %.0f", objects, wv, nv, wl, nl)
	}

	var members []string
	for i := range 2000 {
		members = append(members, fmt.Sprintf(`"m%d": 1`, i))
	}
	refs := func(top string) float64 {
		s := setOf(t, map[string]string{"spec/t.json": schemaDoc(`{"type": "integer", ` + top + `}`),
			"spec/r.json": schemaDoc(`{"type": "array", "items": {"$ref": "spec/t.json"}}`)})
		ints := decode(t, `[`+strings.TrimSuffix(strings.Repeat(`1, `, objects), ", ")+`]`)
		return testing.AllocsPerRun(5, func() { _ = s.Validate("spec/x.json", ints, "spec/r.json") })
	}
	narrow, wide := refs(`"description": "d"`), refs(strings.Join(members, ", "))
	if wide-narrow > objects {
		t.Fatalf("allocations for %d references: %.0f to a wide document against %.0f", objects, wide, narrow)
	}
}

// The named types of spec/types.json are found by an index built once: 131,072 map keys checked
// against a types file of 100,000 entries end at once (a scan per key took minutes).
func TestNamedTypeIndex(t *testing.T) {
	var defs []string
	for i := range 100000 {
		defs = append(defs, fmt.Sprintf(`"t%d": {"type": "string", "x-format": "f%d", "x-maxBytes": 64}`, i, i))
	}
	defs = append(defs, `"member_name": {"type": "string", "x-format": "member_name", "x-maxBytes": 64}`)
	types, err := specjson.Decode([]byte(schemaDoc(`{"$defs": {`+strings.Join(defs, ", ")+`}}`)), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for i := range 65536 {
		keys = append(keys, fmt.Sprintf(`"k%d": 1`, i))
	}
	m := `{` + strings.Join(keys, ", ") + `}`
	data, err := specjson.Decode([]byte(`{"a": `+m+`, "b": `+m+`}`), bigLimits)
	if err != nil {
		t.Fatal(err)
	}
	s := setOf(t, map[string]string{"spec/m.json": schemaDoc(`{"type": "object", "additionalProperties": false, "properties": {
	  "a": {"$ref": "spec/m.json#/$defs/map"}, "b": {"$ref": "spec/m.json#/$defs/map"}},
	  "$defs": {"map": {"type": "object", "additionalProperties": {"type": "integer"}, "x-keys": "member_name", "x-maxMembers": 65536}}}`)})
	s.docs[TypesPath] = types
	s.TypesAbsent = false
	within(t, "131,072 keys of a named type", func() {
		if r := s.Validate("spec/x.json", data, "spec/m.json"); len(r.Findings) != 0 {
			t.Errorf("findings: %v", codes(r.Findings))
		}
	})
}
