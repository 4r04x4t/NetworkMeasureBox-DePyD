package speedconf

import (
	"bytes"
	"os"
	"reflect"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf/internal/subsetgen"
)

// SPD1-R20 (round 2, F5): keys_gen.go is what the generator writes from the schema (itself
// generated from spec/config/keys.json): run go generate after a change of the schema.
func TestKeysGenIsCurrent(t *testing.T) {
	want, err := subsetgen.Render(schema.Load())
	if err != nil {
		t.Fatal(err)
	}
	have, err := os.ReadFile("keys_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, want) {
		t.Fatal("keys_gen.go is not what internal/config/speedconf/gen writes: run go generate ./internal/config/speedconf")
	}
}

// SPD1-R5, R20: every generated row is the schema's row (writers and API aliases left out), every
// field of the reader has one, and the known names are exactly the schema's keys of the sections.
func TestKeyRowsAreTheSchemas(t *testing.T) {
	tb, sub := schema.Load(), newKeyTable()
	for _, k := range keyRows() {
		want, ok := tb.Lookup(k.Name)
		want.Writers, want.APIAliases = nil, nil
		if !ok || !reflect.DeepEqual(k, want) {
			t.Errorf("%s differs from the schema's row", k.Name)
		}
	}
	for _, f := range fieldTable(nil) {
		if _, ok := sub.Lookup(f.name); !ok {
			t.Errorf("%s has no generated row", f.name)
		}
	}
	n := 0
	for _, k := range tb.Keys() {
		if subsetgen.Sections()[k.Section] {
			n++
			if !sub.Known(k.Name) {
				t.Errorf("%s is not a known name", k.Name)
			}
		}
	}
	if n != len(knownNames()) {
		t.Errorf("%d known names, the schema has %d keys in the sections", len(knownNames()), n)
	}
}
