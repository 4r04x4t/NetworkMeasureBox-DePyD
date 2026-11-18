package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/config/schema/internal/keysgen"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// TestRunWritesTheCommittedFile: the command, run as the go:generate directive of package schema
// runs it, writes exactly the committed spec_gen.go.
func TestRunWritesTheCommittedFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "spec_gen.go")
	var errs bytes.Buffer
	if rc := run([]string{"-spec", filepath.Join("..", "..", "..", "..", "spec", "config"), "-out", out}, &errs); rc != 0 {
		t.Fatalf("exit %d: %s", rc, errs.String())
	}
	got, err := os.ReadFile(out) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("..", "spec_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the command's output differs from the committed spec_gen.go")
	}
}

// TestRunRefuses: a folder without the files, a file over the limit and an unknown flag fail,
// and no output is written.
func TestRunRefuses(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out.go")
	var errs bytes.Buffer
	if rc := run([]string{"-spec", dir, "-out", out}, &errs); rc != 1 {
		t.Errorf("no keys.json: exit %d", rc)
	}
	if err := os.WriteFile(filepath.Join(dir, "keys.json"), make([]byte, keysgen.MaxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	errs.Reset()
	if rc := run([]string{"-spec", dir, "-out", out}, &errs); rc != 1 || !strings.Contains(errs.String(), "more than") {
		t.Errorf("a file over the limit: exit %d, %s", rc, errs.String())
	}
	if rc := run([]string{"-bogus"}, &errs); rc != 2 {
		t.Errorf("an unknown flag: exit %d", rc)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("an output was written after a failure")
	}
}
