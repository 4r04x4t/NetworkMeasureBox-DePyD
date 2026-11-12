package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Sample components of catalogue rows 4 and 8 (brief F-06 3.1): small stand-ins that use the
// path table the way product code must, so the tests show the Python faults cannot happen.

// crashFile is the register entry of the sample crash log (STATE/crash/events.log).
func crashFile() map[string]File {
	return map[string]File{"crash.events": {Root: RootState, Name: "crash/events.log"}}
}

// writeCrash appends a crash event to the crash log of the table it is given.
func writeCrash(p *Paths, event string) error {
	root, name, err := p.File("crash.events")
	if err != nil {
		return err
	}
	r, err := p.Root(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := r.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return err
	}
	f, err := r.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(event + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// bundle lists the files a support bundle would collect from the STATE root of the table.
func bundle(p *Paths) ([]string, error) {
	r, err := p.Root(RootState)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	var out []string
	err = fs.WalkDir(r.FS(), ".", func(path string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			out = append(out, path)
		}
		return err
	})
	sort.Strings(out)
	return out, err
}

// Catalogue row 4 (KF-0290): the bundle test needed a file a later test wrote, and a crash event
// went into a real database. Here each test's crash log and bundle live under its own table, so
// a bundle sees only its own test's events whatever order the tests run in, and a writer that
// falls back to HOME is caught by the write guard.
func TestCatalogue04BundleOwnsItsFiles(t *testing.T) {
	a, b := Layout(t, WithFiles(crashFile())), Layout(t, WithFiles(crashFile()))
	if err := writeCrash(a, `{"kind":"crash","component":"sample"}`); err != nil {
		t.Fatal(err)
	}
	if got, err := bundle(a); err != nil || strings.Join(got, ",") != "crash/events.log" {
		t.Fatalf("bundle of a: %v %v", got, err)
	}
	if got, err := bundle(b); err != nil || len(got) != 0 {
		t.Fatalf("bundle of b sees another test's files: %v %v", got, err)
	}
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Guard(tb)
		home, err := os.UserHomeDir()
		if err != nil {
			tb.Fatal(err)
		}
		writeFile(tb, home, "crash.db") // the Python fault: a fallback path outside the table
	})
	if errs := rec.Errors(); len(errs) != 1 || !strings.Contains(errs[0], "crash.db") {
		t.Fatalf("the guard did not catch the fallback write: %v", errs)
	}
}

// stateFile is the register entry of the sample router state (RUN/netd/state.json).
func stateFile() map[string]File {
	return map[string]File{"netd.state": {Root: RootRun, Name: "netd/state.json"}}
}

// chooseUplink is a sample interface choice: it reads the router state through the table.
func chooseUplink(p *Paths) (string, error) {
	root, name, err := p.File("netd.state")
	if err != nil {
		return "", err
	}
	r, err := p.Root(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	data, err := r.ReadFile(name)
	if err != nil {
		return "", err
	}
	var st struct {
		Uplink string `json:"uplink"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&st); err != nil {
		return "", err
	}
	return st.Uplink, nil
}

// Catalogue row 8 (KF-0134): interface choice read the real router state file under /run/nmb.
// Here the state file is a register entry under the test's RUN root: the sample reads the test's
// own state, a table without the entry has no path to fall back to, and the state lies under no
// system path.
func TestCatalogue08StateUnderOwnRun(t *testing.T) {
	p := Layout(t, WithFiles(stateFile()))
	run, _ := p.Dir(RootRun)
	if err := os.MkdirAll(filepath.Join(run, "netd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "netd", "state.json"), []byte(`{"uplink":"usb0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := chooseUplink(p); err != nil || got != "usb0" {
		t.Fatalf("uplink %q %v", got, err)
	}
	for _, sys := range SystemPaths() {
		if under(run, sys) {
			t.Fatalf("RUN %s lies under the system path %s", run, sys)
		}
	}
	rec := NewRecorder(t)
	var err error
	rec.Run(func(tb testing.TB) { _, err = chooseUplink(Layout(tb)) })
	if !IsCode(err, CodeNotFound) || !rec.Failed() {
		t.Fatalf("a table without the entry: %v, failed %v; want not_found and a failed test", err, rec.Failed())
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the sample looked for a file instead of failing on the missing entry")
	}
}
