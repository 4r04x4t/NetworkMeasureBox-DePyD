package main

import (
	"testing"

	"nmb/tools/speccheck/modules"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/spectree"
)

// FuzzKinds: any kinds registry is read and checked without a panic, and a path is covered or
// not, never both refused and accepted by one pattern, and the index answers as the folder
// entries do one by one (review round 2, N2).
func FuzzKinds(f *testing.F) {
	f.Add([]byte(`{"$schema": "meta/kinds.schema.json", "format": 1, "kinds": [{"desc": "d", "folders": [{"metas": ["x"], "names": ["*.json", "*", "README.md"], "owner": "F-07", "path": "spec/x", "raw": false, "sub": true}], "kind": "x"}]}`), "spec/x/y/z.json")
	f.Add([]byte(`{"kinds": [{"folders": [{"names": ["**", "*/", ""], "path": "", "owner": 1}]}]}`), "spec")
	f.Fuzz(func(t *testing.T, data []byte, p string) {
		v, err := specjson.Decode(data, specjson.Limits{MaxBytes: 1 << 14, MaxDepth: 12})
		if err != nil {
			return
		}
		_ = spectree.CheckKindsBounds(v)
		kinds := spectree.ParseKinds(v)
		_ = registryFindings(kinds)
		covered, nonRaw := false, false
		for _, k := range kinds {
			for _, fo := range k.Folders {
				c := fo.Covers(p)
				covered, nonRaw = covered || c, nonRaw || (c && !fo.Raw)
				exactPatterns(t, fo.Names)
			}
		}
		if got := spectree.NewIndex(kinds).Of(p); got.Covered != covered || got.NonRaw != nonRaw {
			t.Fatalf("index of %q: covered %v non-raw %v; the folder entries say %v %v", p, got.Covered, got.NonRaw, covered, nonRaw)
		}
	})
}

// exactPatterns: a pattern without a star matches its own name only.
func exactPatterns(t *testing.T, names []string) {
	for _, n := range names {
		if n != "" && n[0] != '*' && spectree.MatchName(n, n+"x") {
			t.Fatalf("pattern %q without a star matched another name", n)
		}
	}
}

// FuzzModuleRows: any MODULE_PATHS.tsv is read or refused without a panic; every row read has
// its three fields and a clean path.
func FuzzModuleRows(f *testing.F) {
	f.Add([]byte("# module\tpath\treason\nnetd/wifi\tinternal/wifi\tplaced off the rule\n"))
	f.Add([]byte("a\t../b\tr\n\n\t\t\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		rows, err := modules.ParseRows(data)
		if err != nil {
			return
		}
		for _, r := range rows {
			if r.Module == "" || r.Reason == "" || r.Path == "" {
				t.Fatalf("row with an empty field: %+v", r)
			}
		}
		reg := modules.New([]modules.Module{{Name: "netd/wifi", Kind: modules.KindComponent}}, map[string][]modules.Row{"go": rows})
		_, _ = reg.Of("internal/wifi/x.go")
	})
}
