package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nmb/tools/speccheck/specjson"
)

// metaVector is one vector of area meta in the envelope of brief F-07 4.1: op check, input a file
// set, expected output the sorted list of check codes.
type metaVector struct {
	id    string
	files map[string]string
	codes []string
}

// loadMetaVectors reads a vector file of area meta and checks the envelope members this runner
// relies on (the full envelope check is tools/vectors check, F-07b).
func loadMetaVectors(t *testing.T, path string) []metaVector {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a file of this test's own temporary or testdata folder
	if err != nil {
		t.Fatal(err)
	}
	v, err := specjson.Decode(b, specjson.DefaultLimits())
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if v.Get("$schema").Text() != "meta/vector.schema.json" || v.Get("area").Text() != "meta" || v.Get("op").Text() != "check" || v.Get("format").Str != "1" {
		t.Fatalf("%s: not a vector file of area meta, op check", path)
	}
	var out []metaVector
	for _, vec := range v.Get("vectors").Items {
		mv := metaVector{id: vec.Get("id").Text(), files: map[string]string{}}
		if !strings.HasPrefix(mv.id, "meta.check.") {
			t.Fatalf("%s: vector id %q", path, mv.id)
		}
		for _, f := range vec.Get("input").Get("files").Items {
			mv.files[f.Get("path").Text()] = f.Get("text").Text()
		}
		for _, c := range vec.Get("expect").Get("output").Get("codes").Items {
			mv.codes = append(mv.codes, c.Text())
		}
		if !slices.IsSorted(mv.codes) {
			t.Fatalf("%s: %s: expected codes not sorted", path, mv.id)
		}
		out = append(out, mv)
	}
	return out
}

// T-META-1 (the vectors F-07a owns): meta/map-form and meta/x-any-scope (O-F04-661),
// meta/ref-cycle and meta/ref-depth (O-F04-703). Each vector's file set is laid over the
// repository's spec/kinds.json and spec/meta/ in a new tree; speccheck with every built check
// gives exactly the vector's check codes. meta/routes-forms is F-07f's and
// meta/text-files-wrapped C-06's; they run through this runner when they arrive.
func TestMetaVectors(t *testing.T) {
	paths, err := filepath.Glob("testdata/meta/*.json")
	if err != nil || len(paths) < 4 {
		t.Fatalf("vector files: %v %v", paths, err)
	}
	var all []metaVector
	for _, p := range paths {
		all = append(all, loadMetaVectors(t, p)...)
	}
	ids := map[string]bool{}
	for _, mv := range all {
		if ids[mv.id] {
			t.Fatalf("vector id %s twice", mv.id)
		}
		ids[mv.id] = true
		t.Run(mv.id, func(t *testing.T) {
			fs := check(t, mkTree(t, mv.files))
			if got := codeSet(fs); !slices.Equal(got, mv.codes) {
				t.Fatalf("codes %v, want %v:\n%s", got, mv.codes, dump(fs))
			}
		})
	}
}
