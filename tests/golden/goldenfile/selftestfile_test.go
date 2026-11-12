package goldenfile

import (
	"path/filepath"
	"strings"
	"testing"
)

// The harness hash of T-CASE-5 changes with every harness file, the selftest package (the Go
// adapter of T-DIFF-1..9) included, and with the selftest row of groups.tsv, and with nothing else
// of that table (verifier F-05a round 3, minor 5).
func TestHarnessHashCoversSelftestAdapterAndRow(t *testing.T) {
	root := t.TempDir()
	for _, h := range HarnessFiles() {
		p := filepath.Join(root, filepath.FromSlash(h))
		if filepath.Ext(h) == "" {
			p = filepath.Join(p, "x.txt")
		}
		write(t, p, "planted harness file\n")
	}
	groups := groupsHeader + "\nselftest\tF-05\t-\tcall\techo\t-\t-\t-\t-\t-\t-\nother\tX-91\t-\tcall\tcalc\t-\t-\t-\t-\t-\t-\n"
	gpath := filepath.Join(root, "tests/golden/groups.tsv")
	write(t, gpath, groups)
	base := harnessHashOf(t, root)
	change := func(name, path, text, restore string, wantChange bool) {
		t.Helper()
		write(t, path, text)
		if got := harnessHashOf(t, root); (got != base) != wantChange {
			t.Errorf("%s: hash changed %v, want %v", name, got != base, wantChange)
		}
		write(t, path, restore)
	}
	const file = "planted harness file\n"
	change("selftest adapter", filepath.Join(root, "tests/golden/selftest/x.txt"), "changed\n", file, true)
	change("capture driver", filepath.Join(root, "tests/golden/capture/x.txt"), "changed\n", file, true)
	change("selftest row", gpath, strings.Replace(groups, "\techo\t", "\techo,parse_int\t", 1), groups, true)
	change("another row", gpath, strings.Replace(groups, "\tcalc\t", "\tcalc,parse\t", 1), groups, false)
	write(t, gpath, groupsHeader+"\n")
	if _, err := HarnessHash(root); err == nil {
		t.Error("a groups.tsv without the selftest row gave a hash")
	}
}

func harnessHashOf(t *testing.T, root string) string {
	t.Helper()
	h, err := HarnessHash(root)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
