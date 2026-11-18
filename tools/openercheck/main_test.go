package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func realAllowList(t testing.TB) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "spec", "files", "openers.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRepositoryOpeners is T-30 on this tree (REQ-CL-0390, O-F04-005, O-F04-645): no package
// outside spec/files/openers.json names nmb.conf, its lock or its temporary files.
func TestRepositoryOpeners(t *testing.T) {
	var out, errs bytes.Buffer
	if rc := run([]string{filepath.Join("..", "..")}, &out, &errs); rc != 0 {
		t.Errorf("openercheck on the repository: exit %d\n%s%s", rc, out.String(), errs.String())
	}
}

// writeModule writes a small module with the real allow-list and the given files.
func writeModule(t *testing.T, allow []byte, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module nmb\n\ngo 1.27.0\n"
	files["spec/files/openers.json"] = string(allow)
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func goFile(pkg, lit string) string {
	return "package " + pkg + "\n\nconst name = " + lit + "\n"
}

// TestPlantedOpener (O-F04-198): a planted opener in a package outside the allow-list fails the
// check, by entry id, by file name and by the temporary prefix; the store's package, test files,
// the test bed and testdata do not count.
func TestPlantedOpener(t *testing.T) {
	dir := writeModule(t, realAllowList(t), map[string]string{
		"internal/config/store.go":           goFile("config", `"nmb.conf"`),
		"internal/usbimport/open.go":         goFile("usbimport", `"CONFIG/nmb.conf"`),
		"internal/priv/sync.go":              goFile("priv", "`.nmb.conf.1234.tmp`"),
		"internal/priv/lock.go":              goFile("priv", `"/etc/nmb/nmb.conf.lock"`),
		"internal/priv/ok.go":                goFile("priv", `"nmb.config is another name"`),
		"internal/priv/sync_test.go":         goFile("priv", `"nmb.conf"`),
		"internal/testbed/host/x.go":         goFile("host", `"nmb.conf"`),
		"internal/priv/testdata/fixture.go":  goFile("fixture", `"nmb.conf"`),
		"internal/config/migrate/migrate.go": goFile("migrate", `"nmb.conf"`),
	})
	var out, errs bytes.Buffer
	rc := run([]string{dir}, &out, &errs)
	got := out.String()
	for _, want := range []string{"internal/usbimport/open.go:3", "internal/priv/sync.go:3", "internal/priv/lock.go:3",
		"internal/config/migrate/migrate.go:3"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing finding %s in\n%s", want, got)
		}
	}
	if rc != 1 || strings.Count(got, "\n") != 4 {
		t.Errorf("exit %d, want 1 with four findings:\n%s%s", rc, got, errs.String())
	}
}

func mutateAllow(t *testing.T, f func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(realAllowList(t), &doc); err != nil {
		t.Fatal(err)
	}
	f(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func opener(doc map[string]any, i int) map[string]any {
	return doc["openers"].([]any)[i].(map[string]any)
}

// TestAllowListRules (O-F04-199, O-F04-645): the list's own rules refuse their faults.
func TestAllowListRules(t *testing.T) {
	if _, err := ParseAllowList(realAllowList(t)); err != nil {
		t.Fatalf("the real allow-list: %v", err)
	}
	cases := map[string]func(map[string]any){
		"P-03 opens":    func(d map[string]any) { opener(d, 2)["owner"], opener(d, 2)["package"] = "P-03", "pending:P-03" },
		"second writer": func(d map[string]any) { opener(d, 2)["mode"] = "write" },
		"writer of another owner": func(d map[string]any) {
			opener(d, 2)["owner"], opener(d, 2)["package"], opener(d, 2)["mode"] = "P-06", "nmb/internal/config", "write"
		},
		"writer package":     func(d map[string]any) { opener(d, 1)["package"] = "nmb/internal/other" },
		"no writer":          func(d map[string]any) { opener(d, 0)["mode"], opener(d, 1)["mode"] = "read", "read" },
		"no reading rules":   func(d map[string]any) { opener(d, 3)["reading_rules"] = false },
		"no reason":          func(d map[string]any) { opener(d, 4)["reason"] = " " },
		"pending of another": func(d map[string]any) { opener(d, 5)["package"] = "pending:P-06" },
		"entry not listed":   func(d map[string]any) { opener(d, 3)["entry"] = "CONFIG/other" },
		"no entry":           func(d map[string]any) { delete(opener(d, 4), "entry") },
		"bad package":        func(d map[string]any) { opener(d, 0)["package"] = "github.com/x/y" },
		"unknown member":     func(d map[string]any) { d["extra"] = 1 },
		"wrong schema":       func(d map[string]any) { d["$schema"] = "meta/other.json" },
	}
	for name, f := range cases {
		if _, err := ParseAllowList(mutateAllow(t, f)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	a, _ := ParseAllowList(realAllowList(t))
	if a.Allowed("pending:P-06") || !a.Allowed("nmb/internal/config") || a.Allowed("nmb/internal/config/migrate") {
		t.Errorf("Allowed: a pending entry allows nothing, the store's package exactly")
	}
}

func TestUsage(t *testing.T) {
	var out, errs bytes.Buffer
	if rc := run([]string{"a", "b"}, &out, &errs); rc != 2 {
		t.Errorf("two folders: exit %d", rc)
	}
	if rc := run([]string{t.TempDir()}, &out, &errs); rc != 2 {
		t.Errorf("no go.mod: exit %d", rc)
	}
}

// TestContainsTokenBoundary: a name inside a longer word is not the name.
func TestContainsTokenBoundary(t *testing.T) {
	for s, want := range map[string]bool{"nmb.conf": true, "/etc/nmb/nmb.conf": true, "xnmb.conf": false,
		"nmb.confx": false, "a_nmb.conf": false, "nmb.conf.lock": false} {
		if got := containsToken(s, "nmb.conf"); got != want {
			t.Errorf("containsToken(%q) = %v, want %v", s, got, want)
		}
	}
}
