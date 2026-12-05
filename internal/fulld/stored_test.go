//go:build !router

package fulld

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/web/api/backup"
)

// The stored backups are files of the state folder, mode 0600; a missing slot is ErrMissing.
func TestStoredFiles(t *testing.T) {
	p := storedPlaces(t)
	s := storedFiles{p}
	if _, err := s.Read(backup.SlotName(1)); !errors.Is(err, backup.ErrMissing) {
		t.Fatalf("missing: %v", err)
	}
	if err := s.Write(backup.SlotName(1), []byte(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(p.StateRoot, folderName, backup.SlotName(1)))
	if err != nil || fi.Mode().Perm() != stateFileMode {
		t.Fatalf("%v %v", fi, err)
	}
	if b, err := s.Read(backup.SlotName(1)); err != nil || string(b) != `{"x":1}` {
		t.Fatalf("%q %v", b, err)
	}
	for range 2 { // a second remove of a gone slot is no error
		if s.Remove(backup.SlotName(1)) != nil {
			t.Fatal("remove")
		}
	}
}

// Without the marker nothing is erased; with it the database files and the history files of the
// state folder go, the other files of the folder (login, settings, stored backups) stay, and a
// link is never followed.
func TestEraseMarkedHistory(t *testing.T) {
	p := storedPlaces(t)
	state := filepath.Join(p.StateRoot, folderName)
	run, persist := filepath.Join(p.RunRoot, historyFolder), filepath.Join(p.StateRoot, historyFolder)
	outside := filepath.Join(t.TempDir(), "outside")
	files := map[string]bool{ // path: erased
		filepath.Join(run, "nmb.db"): true, filepath.Join(persist, "nmb.db"): true,
		filepath.Join(state, "pm-20261201.txt"): true, filepath.Join(state, "outages-2026-12.txt"): true,
		filepath.Join(state, "results.01.jsonl"): true, filepath.Join(state, "bot-settings.conf"): false,
		filepath.Join(state, backup.SlotName(1)): false, outside: false,
	}
	for _, d := range []string{run, persist} {
		mkdir0700(t, d)
	}
	for f := range files {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(state, "pm-link.txt")); err != nil {
		t.Fatal(err)
	}
	if p.eraseMarkedHistory() {
		t.Fatal("erased without the marker")
	}
	if err := p.markHistoryErase(); err != nil {
		t.Fatal(err)
	}
	if !p.eraseMarkedHistory() {
		t.Fatal("not erased with the marker")
	}
	for f, gone := range files {
		if _, err := os.Lstat(f); (err != nil) != gone {
			t.Errorf("%s: erased %v, want %v", f, err != nil, gone)
		}
	}
	if _, err := os.Lstat(filepath.Join(state, historyEraseMarker)); err == nil || p.eraseMarkedHistory() {
		t.Fatal("the marker stayed")
	}
}

func storedPlaces(t *testing.T) Places {
	t.Helper()
	p := bedPlaces(t)
	p.RunRoot = t.TempDir()
	mkdir0700(t, filepath.Join(p.StateRoot, folderName))
	return p
}

func mkdir0700(t *testing.T, d string) {
	t.Helper()
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o700); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}
