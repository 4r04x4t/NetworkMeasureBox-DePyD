//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BOT-LIVE: a helper that has not run yet (no state folder; systemd makes it at the first run)
// still counts as installed when its program is there. The old check (state folder only) said
// "not installed" on every fresh install, so nmbd never asked the helper: chicken and egg.
func TestHelperInstalledBeforeFirstRun(t *testing.T) {
	root := t.TempDir()
	state, lib := filepath.Join(root, "var-lib-nmb-botact"), filepath.Join(root, "lib")
	if err := os.Mkdir(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	if helperInstalled(state, "nmb-botact-apply", []string{lib}) {
		t.Fatal("neither the folder nor the program: installed")
	}
	prog := filepath.Join(lib, "nmb-botact-apply")
	if err := os.WriteFile(prog, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if helperInstalled(state, "nmb-botact-apply", []string{lib}) {
		t.Fatal("a program that is not executable: installed")
	}
	if err := os.Chmod(prog, 0o755); err != nil {
		t.Fatal(err)
	}
	if !helperInstalled(state, "nmb-botact-apply", []string{filepath.Join(root, "none"), lib}) {
		t.Fatal("the program is there but the helper never ran: not installed (the old check's fault)")
	}
	if err := os.Mkdir(state, 0o755); err != nil {
		t.Fatal(err)
	}
	if !helperInstalled(state, "other", nil) {
		t.Fatal("the state folder exists: not installed")
	}
}

// BOT-LIVE: every page with a root helper uses helperAt, not the bare state folder.
func TestNoPageChecksOnlyTheStateFolder(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		b, err := os.ReadFile(f) // #nosec G304 -- this package's own files
		if err != nil {
			t.Fatal(err)
		}
		if f != "helper_test.go" && containsStateStat(string(b)) {
			t.Errorf("%s: Helper checks only a state folder (use helperAt)", f)
		}
	}
}

func containsStateStat(s string) bool {
	for _, p := range []string{"os.Stat(botact.StateDir)", "os.Stat(sysact.StateDir)", "os.Stat(components.StateDir)"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
