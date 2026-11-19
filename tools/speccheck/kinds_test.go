package main

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"

	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/spectree"
)

func realKinds(t *testing.T) []spectree.Kind {
	t.Helper()
	b, err := os.ReadFile(repoRoot + "/" + spectree.KindsPath)
	if err != nil {
		t.Fatal(err)
	}
	v, err := specjson.Decode(b, specjson.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return spectree.ParseKinds(v)
}

// T-KIND-1: every kind of roadmap 6B.8 point 1 is registered with a folder, an owner and a
// meta-schema; the country data are the kind with the two folders spec/countries and
// data/countries; each one taken away fails.
func TestKindsOfTheRoadmap(t *testing.T) {
	kinds := realKinds(t)
	if fs := registryFindings(kinds); len(fs) != 0 {
		t.Fatalf("the real registry:\n%s", dump(fs))
	}
	// The nine kinds of roadmap 6B.8 point 1 (DEPYTHONIZATION_ROADMAP.md@ad3758c:921), written here
	// again so that the test does not take the list from the code under test.
	for _, id := range []string{"config", "formats", "api", "csv", "codes", "protocols", "limits", "texts", "countries"} {
		without := slices.DeleteFunc(slices.Clone(kinds), func(k spectree.Kind) bool { return k.ID == id })
		if !slices.Contains(codeSet(registryFindings(without)), codeKindsMissing) {
			t.Errorf("kind %s taken away: not refused", id)
		}
	}
	noMeta := slices.Clone(kinds)
	for i := range noMeta {
		if noMeta[i].ID == "csv" {
			noMeta[i].Folders = []spectree.Folder{{Path: "spec/csv", Owner: "R-02", Names: []string{"*.json"}}}
		}
	}
	if !slices.Contains(codeSet(registryFindings(noMeta)), codeKindsNoMeta) {
		t.Error("a kind without a meta-schema passed")
	}
	oneFolder := slices.Clone(kinds)
	for i := range oneFolder {
		if oneFolder[i].ID == "countries" {
			oneFolder[i].Folders = oneFolder[i].Folders[:1]
		}
	}
	if !slices.Contains(codeSet(registryFindings(oneFolder)), codeKindsCountries) {
		t.Error("country data with one folder passed")
	}
	bad := []spectree.Kind{{ID: "x", Folders: []spectree.Folder{{Path: "docs", Owner: "someone", Names: []string{"a*b", "**"}}}}}
	got := codeSet(registryFindings(bad))
	for _, c := range []string{codeKindsPath, codeKindsOwner, codeKindsPattern} {
		if !slices.Contains(got, c) {
			t.Errorf("folder forms: no %s in %v", c, got)
		}
	}
}

// T-KIND-2: every file of the layout of F-04.md 1.6 (cli/screens.json and config/README.md
// included, O-F04-124, and the files of brief F-07 section 10 B1) belongs to a kind of the real
// registry; a planted file that no kind covers fails.
func TestKindsCoverTheLayout(t *testing.T) {
	kinds := realKinds(t)
	f, err := os.Open("testdata/layout.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		p := strings.TrimSpace(sc.Text())
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		n++
		if !covered(kinds, p) {
			t.Errorf("layout file %s belongs to no kind", p)
		}
	}
	if n < 100 {
		t.Fatalf("only %d layout paths read", n)
	}
	// The folders below a folder entry count only with sub: true (spec/codes and spec/meta have
	// sub: false, spec/api/schemas and spec/vectors sub: true).
	for _, p := range []string{"spec/codes/x/y.json", "spec/meta/old/a.schema.json"} {
		if covered(kinds, p) {
			t.Errorf("%s in a sub-folder of a folder without sub is covered", p)
		}
	}
	for _, p := range []string{"spec/api/schemas/net/x/y.in.json", "spec/vectors/net/dns/a.json"} {
		if !covered(kinds, p) {
			t.Errorf("%s in a sub-folder of a folder with sub is not covered", p)
		}
	}
	for _, p := range []string{"spec/foo/x.json", "spec/config/keys.ini", "spec/db/columns.tsv", "spec/x.json", "data/x.json"} {
		if covered(kinds, p) {
			t.Errorf("planted %s is covered", p)
		}
	}
	dir := mkTree(t, map[string]string{"spec/foo/x.json": `{"$schema": "meta/kinds.schema.json"}`, "spec/vectors/a/b.json": `{"$schema": "meta/kinds.schema.json", "format": 1, "kinds": []}`})
	fs := check(t, dir, "kinds")
	if !has(fs, codeKindsUncovered, "spec/foo/x.json") || !has(fs, codeKindsMeta, "spec/vectors/a/b.json") {
		t.Fatalf("planted files:\n%s", dump(fs))
	}
}

func covered(kinds []spectree.Kind, p string) bool {
	for _, k := range kinds {
		for _, f := range k.Folders {
			if f.Covers(p) {
				return true
			}
		}
	}
	return false
}
