package main

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/tools/speccheck/modules"
	"nmb/tools/speccheck/schema"
)

const modsJSON = `{"$schema": "meta/modules.schema.json", "format": 1, "modules": [
 {"desc": "clock", "kind": "component", "module": "clock", "owner": "C-05"},
 {"desc": "probe", "kind": "component", "module": "probe", "owner": "M-01"},
 {"desc": "outage", "kind": "component", "module": "probe/outage", "owner": "M-02"},
 {"desc": "wifi", "kind": "component", "module": "netd/wifi", "owner": "N-07"},
 {"desc": "firewall backend", "kind": "platform", "module": "netd/firewall", "owner": "N-02"}]}`

const register = `# Register

### KF-0001: a

- Package that proves it: M-01 (also C-05)

### KF-0002: b

- Package that proves it: F-07a

### KF-0003: c

- Package that proves it: S-11
`

func moduleTree(t *testing.T, extra map[string]string) string {
	t.Helper()
	files := map[string]string{
		"spec/modules.json":                  modsJSON,
		"KNOWN_PYTHON_FAULTS.md":             register,
		"internal/clock/clock.go":            "package clock\n",
		"internal/probe/probe.go":            "package probe\n",
		"internal/probe/outage/outage.go":    "package outage\n",
		"internal/testbed/host/host.go":      "package host\n",
		"internal/buildinfo/b.go":            "package buildinfo\n",
		"platform/netd/firewall/firewall.go": "package firewall\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	return mkTree(t, files)
}

// T-MOD-1..4: an unregistered package fails; a proving package without a module that is not a
// process package fails; a module entry with a tree path is refused by the meta-schema; a package
// off the rule passes only with its MODULE_PATHS.tsv row, and a row for a module that follows the
// rule fails (one copy). (T-MOD-2, an area without a module, is the vector-areas meta-schema of
// F-07b with required module and x-ref-kind module, the mechanism of TestCrossReferences.)
func TestModules(t *testing.T) {
	fs := check(t, moduleTree(t, map[string]string{"internal/wifi/w.go": "package wifi\n", "internal/stray/s.go": "package stray\n"}), "modules")
	if !has(fs, codeModulesUnregistered, "internal/stray") || !has(fs, codeModulesUnregistered, "internal/wifi") {
		t.Errorf("unregistered packages passed:\n%s", dump(fs))
	}
	if !has(fs, codeModulesProver, "KNOWN_PYTHON_FAULTS.md", "line 13") {
		t.Errorf("S-11 proves an entry and owns no module:\n%s", dump(fs))
	}
	if len(fs) != 3 {
		t.Errorf("want three findings:\n%s", dump(fs))
	}
	ok := check(t, moduleTree(t, map[string]string{"internal/wifi/w.go": "package wifi\n",
		"internal/MODULE_PATHS.tsv": "# module\tpath\treason\nnetd/wifi\tinternal/wifi\tplanted: placed off the rule\n"}), "modules")
	if len(ok) != 1 || ok[0].Code != codeModulesProver {
		t.Errorf("a package placed by its row:\n%s", dump(ok))
	}
	twice := check(t, moduleTree(t, map[string]string{"internal/MODULE_PATHS.tsv": "probe\tinternal/probe\tfollows the rule\nnope\tinternal/nope\tunknown\n"}), "modules")
	if !has(twice, codeModulesPaths, "internal/MODULE_PATHS.tsv", "line 1") || !has(twice, codeModulesPaths, "internal/MODULE_PATHS.tsv", "line 2") {
		t.Errorf("rows that copy the rule or name no module passed:\n%s", dump(twice))
	}
	path := check(t, moduleTree(t, map[string]string{"spec/modules.json": `{"$schema": "meta/modules.schema.json", "format": 1, "modules": [
	 {"desc": "d", "kind": "component", "module": "clock", "owner": "C-05", "path": "internal/clock"}]}`}), "schema")
	if !has(path, schema.CodeUnknownMember, "spec/modules.json", "/modules/0/path") {
		t.Errorf("a module entry with a tree path passed the meta-schema:\n%s", dump(path))
	}
}

// Of: the longest registered module whose path holds the file.
func TestModulesOf(t *testing.T) {
	reg := modules.New([]modules.Module{{Name: "probe", Kind: "component"}, {Name: "probe/outage", Kind: "component"},
		{Name: "netd/wifi", Kind: "component"}, {Name: "netd/link", Kind: "platform"}},
		map[string][]modules.Row{"go": {{Module: "netd/wifi", Path: "internal/wifi"}}})
	for file, want := range map[string]string{
		"internal/probe/x.go": "probe", "internal/probe/outage/x.go": "probe/outage", "internal/probeX/x.go": "",
		"internal/wifi/w.go": "netd/wifi", "internal/netd/wifi/w.go": "", "platform/netd/link/l.go": "netd/link",
		"internal/netd/link/l.go": "", "c/src/probe/outage/x.c": "probe/outage", "spec/vectors/x.json": "",
	} {
		if got, _ := reg.Of(file); got != want {
			t.Errorf("Of(%s) = %q, want %q", file, got, want)
		}
	}
}

func TestModuleRows(t *testing.T) {
	for _, bad := range []string{"a\tb\n", "a\t../b\tr\n", "\tb\tr\n", "a\tb\t\n", "a\t/b\tr\n"} {
		if _, err := modules.ParseRows([]byte(bad)); err == nil {
			t.Errorf("ParseRows(%q) accepted", bad)
		}
	}
	rows, err := modules.ParseRows([]byte("# c\n\nx\tinternal/y\tbecause\n"))
	if err != nil || len(rows) != 1 || rows[0].Line != 3 {
		t.Fatalf("ParseRows: %+v %v", rows, err)
	}
}

// Without spec/modules.json the packages of a code tree have no module: one modules_missing
// finding names their count and the first (fail closed); a tree without packages needs none.
// This is the one finding of the real tree today (TestRealTreePasses).
func TestModulesMissing(t *testing.T) {
	fs := check(t, moduleTree(t, map[string]string{"spec/modules.json": ""}), "modules")
	if len(fs) != 1 || !has(fs, codeModulesMissing, modulesPath) {
		t.Fatalf("no registry, five packages:\n%s", dump(fs))
	}
	if none := check(t, mkTree(t, nil), "modules"); len(none) != 0 {
		t.Fatalf("no registry and no package:\n%s", dump(none))
	}
}

// A MODULE_PATHS.tsv that cannot be read as a regular file of the tree (here a link) is a
// finding naming it, never skipped.
func TestModuleRowsUnreadable(t *testing.T) {
	dir := moduleTree(t, nil)
	if err := os.Symlink("../spec/modules.json", filepath.Join(dir, "internal", "MODULE_PATHS.tsv")); err != nil {
		t.Fatal(err)
	}
	if fs := check(t, dir, "modules"); !has(fs, codeModulesPaths, "internal/MODULE_PATHS.tsv") {
		t.Fatalf("a linked exceptions file was skipped:\n%s", dump(fs))
	}
}
