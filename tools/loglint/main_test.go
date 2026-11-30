package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// T-C03-15 and T-C03-67 (O-F04-295, O-F04-323): loglint passes on the module and finds every
// planted call site of its test module, and nothing else: a non-constant or ungrammatical event,
// a reserved key, a listed name, a whole value in msg, the default loggers, a pass-through
// Scrubber outside C-04; a test file, C-04's own package, a package function named Error and an
// ignored line pass.
func TestPlantedCallSites(t *testing.T) {
	names := filepath.Join(t.TempDir(), "names.json")
	if err := os.WriteFile(names, []byte(`["password","psk"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run([]string{"-module", "nmb", "-names", names, "testdata/mod"}, &out, &errOut)
	want := []string{
		"internal/app/app.go:21: event:", "internal/app/app.go:22: event:", "internal/app/app.go:23: event:",
		"internal/app/app.go:24: reserved:", "internal/app/app.go:25: name:", "internal/app/app.go:26: struct-msg:",
		"internal/app/app.go:27: struct-msg:", "internal/app/app.go:30: std-logger:", "internal/app/app.go:31: std-logger:",
		"internal/app/app.go:44: scrubber:",
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 1 || len(lines) != len(want) {
		t.Fatalf("exit %d, findings:\n%s\n%s", code, out.String(), errOut.String())
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("finding %d: %q, want %q", i, lines[i], w)
		}
	}
}

// The module itself has no finding.
func TestModulePasses(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"../.."}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, out.String(), errOut.String())
	}
}

func FuzzLoglintSource(f *testing.F) {
	f.Add([]byte("package p\nimport obslog \"nmb/internal/obs/log\"\nfunc f(l *obslog.Logger) { l.Warn(\"a_b\", \"m\") }\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "p.go"), src, 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if code := run([]string{"-module", "nmb", dir}, &out, &errOut); code < 0 || code > 2 {
			t.Fatalf("exit %d", code)
		}
	})
}
