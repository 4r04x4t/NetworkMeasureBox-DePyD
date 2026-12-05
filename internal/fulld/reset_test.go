//go:build !router

package fulld

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/maint"
	"nmb/internal/web/api/backup"
	"nmb/internal/web/api/crashes"
)

// RESET-F1: nmbd's part removes its settings files and its own login file, keeps the box id,
// the stored backups and the history, and writes one request of the helper's closed form.
func TestResetOwnFilesAndRequest(t *testing.T) {
	p := storedPlaces(t)
	state := filepath.Join(p.StateRoot, folderName)
	mkdir0700(t, filepath.Join(state, maintFolder))
	gone := []string{botConfFile, boxConfFile, themeFile, ownLoginName}
	kept := []string{boxUIDFile, backup.SlotName(1), "pm-20261201.txt"}
	for _, f := range append(append([]string{}, gone...), kept...) {
		if err := os.WriteFile(filepath.Join(state, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pages := 0
	r := p.resetDeps(func() error { pages++; return nil })
	if r.PageFiles() != nil || r.OwnLogin() != nil || pages != 1 {
		t.Fatal("own files")
	}
	checkGoneAndKept(t, state, gone, kept)
	if err := r.Root([]string{maint.PartLogin, maint.PartVPN}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(state, maintFolder, "want")) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	w, perr := maint.ParseWant(b)
	if err != nil || perr != nil || w.Action != maint.ActFactoryReset || len(w.Clear) != 2 || w.By != maint.ByWeb {
		t.Fatalf("%s %v %v", b, err, perr)
	}
	if r.Root([]string{"nmb.conf"}) == nil {
		t.Fatal("a part outside the helper's list was sent")
	}
}

// checkGoneAndKept: the files in gone are removed, those in kept stay.
func checkGoneAndKept(t *testing.T, state string, gone, kept []string) {
	t.Helper()
	for _, f := range gone {
		if _, err := os.Lstat(filepath.Join(state, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stays", f)
		}
	}
	for _, f := range kept {
		if _, err := os.Lstat(filepath.Join(state, f)); err != nil {
			t.Errorf("%s gone", f)
		}
	}
}

// RESET-F2: a page part that fails stops before nmbd's own files go.
func TestResetPagesFailFirst(t *testing.T) {
	p := storedPlaces(t)
	state := filepath.Join(p.StateRoot, folderName)
	if err := os.WriteFile(filepath.Join(state, botConfFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p.resetDeps(func() error { return errors.New("netd") }).PageFiles() == nil {
		t.Fatal("no error")
	}
	if _, err := os.Lstat(filepath.Join(state, botConfFile)); err != nil {
		t.Fatal("removed after a failed page part")
	}
}

// RESET-C3: the run before's trace in the run folder is added once to the state folder's list,
// masked, and a list file that is not a list is left alone.
func TestNoteCrash(t *testing.T) {
	p := storedPlaces(t)
	plantCrashTrace(t, p)
	f := crashFiles{p}
	tr := crashes.Trace{Program: crashProgram, Found: 7, Text: p.lastCrash()}
	for range 2 { // the same trace twice: noted once
		if noteCrash(f, tr) != nil {
			t.Fatal("note")
		}
	}
	b, _ := f.Read()
	l, err := crashes.Parse(b)
	if err != nil || len(l) != 1 || strings.Contains(l[0].Head, "hunter2pass") || l[0].Program != "nmbd" {
		t.Fatalf("%s %v", b, err)
	}
	if f.Write([]byte(`{"x":1}`)) != nil || noteCrash(f, crashes.Trace{Text: []byte("other")}) == nil {
		t.Fatal("a broken list was overwritten")
	}
	if f.Remove() != nil {
		t.Fatal("remove")
	}
	if b, err := f.Read(); err != nil || b != nil {
		t.Fatal("after remove")
	}
}

// LEFTOVERS-1 item 1: a trace the helper handed over is added once under the service's name,
// masked, and its file removed; a link or an oversized file is not taken.
func TestCrashImportTakesHandedOverTraces(t *testing.T) {
	p := storedPlaces(t)
	dir := t.TempDir()
	write := func(u, text string) {
		if err := os.WriteFile(filepath.Join(dir, maint.CrashImportName(u)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("nmb-netd.service", "panic: http://user:hunter2pass@example.com/x\ngoroutine 1 [running]:\n")
	write("nmb-bot.service", strings.Repeat("x", maint.CrashTraceMax+1))
	out := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(out, []byte("panic: outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, maint.CrashImportName("nmb-wg.service"))); err != nil {
		t.Fatal(err)
	}
	f := crashFiles{p}
	crashImport{dir: dir, files: f, clk: fakeClock()}.run()
	b, _ := f.Read()
	l, err := crashes.Parse(b)
	if err != nil || len(l) != 1 || l[0].Program != "nmb-netd" || strings.Contains(l[0].Head, "hunter2pass") || l[0].Found != fakeClock().Wall().Unix() {
		t.Fatalf("%s %v", b, err)
	}
	for _, u := range []string{"nmb-netd.service", "nmb-bot.service"} {
		if _, err := os.Lstat(filepath.Join(dir, maint.CrashImportName(u))); !os.IsNotExist(err) {
			t.Fatalf("%s: file kept", u)
		}
	}
}

// plantCrashTrace makes the run folder with the modes nmbd expects and writes the run before's
// trace there, with a credential in it; before the trace there is none to read.
func plantCrashTrace(t *testing.T, p Places) {
	t.Helper()
	run := filepath.Join(p.RunRoot, folderName)
	if err := os.Chmod(p.RunRoot, 0o755); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := os.Mkdir(run, 0o750); err != nil || os.Chmod(run, 0o750) != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if p.lastCrash() != nil {
		t.Fatal("a trace without a file")
	}
	trace := "panic: http://user:hunter2pass@example.com/x\ngoroutine 1 [running]:\n" // #nosec G101 -- test data, no real credential
	if err := os.WriteFile(filepath.Join(run, lastCrashFile), []byte(trace), 0o600); err != nil {
		t.Fatal(err)
	}
}
