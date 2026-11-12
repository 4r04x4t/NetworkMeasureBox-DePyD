package host

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestMain(m *testing.M) { Main(m) }

func under(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// KF-0134, REQ-DV-0012, REQ-TS-0098, REQ-CL-0236, REQ-CL-0439: every root of a test's table lies
// under the test's own folders, none at or under a path of the system table.
func TestLayoutNeverSystem(t *testing.T) {
	p := Layout(t)
	run, _ := p.Dir(RootRun)
	allowed := []string{p.Base(), filepath.Dir(run)}
	if d := filepath.Dir(run); d != os.TempDir() && d != shortTempRoot {
		t.Fatalf("RUN at %s is neither under the binary's TMPDIR nor under the short folder", run)
	}
	for _, r := range AllRoots() {
		d, err := p.Dir(r)
		if err != nil {
			t.Fatalf("root %s: %v", r, err)
		}
		if !under(d, allowed[0]) && !under(d, allowed[1]) {
			t.Errorf("root %s at %s is outside the test's folders %v", r, d, allowed)
		}
		for _, sys := range SystemPaths() {
			if under(d, sys) {
				t.Errorf("root %s at %s lies under the system path %s", r, d, sys)
			}
		}
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			t.Errorf("root %s: not a folder: %v", r, err)
		}
	}
}

// T-PATH-1: asking for an unknown root or file fails the test; there is no fallback.
func TestLayoutUnknownRootFails(t *testing.T) {
	rec := NewRecorder(t)
	var dirErr, fileErr error
	rec.Run(func(tb testing.TB) {
		p := Layout(tb)
		_, dirErr = p.Dir("SPOOL")
		_, _, fileErr = p.File("no.such.file")
	})
	if !IsCode(dirErr, CodeNotFound) || !IsCode(fileErr, CodeNotFound) {
		t.Fatalf("errors %v, %v; want not_found for both", dirErr, fileErr)
	}
	if len(rec.Errors()) != 2 {
		t.Fatalf("the test was failed %d times, want 2: %v", len(rec.Errors()), rec.Errors())
	}
}

// KF-0134: two tests' layouts, made in parallel, share no lock or state path.
func TestTwoLayoutsShareNoPath(t *testing.T) {
	var mu sync.Mutex
	var tables []map[string]string
	t.Run("group", func(t *testing.T) {
		for _, name := range []string{"a", "b"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				p := Layout(t)
				mu.Lock()
				tables = append(tables, p.Roots())
				mu.Unlock()
			})
		}
	})
	if len(tables) != 2 {
		t.Fatalf("got %d layouts", len(tables))
	}
	for _, r1 := range tables[0] {
		for _, r2 := range tables[1] {
			if under(r1, r2) || under(r2, r1) {
				t.Errorf("roots %s and %s overlap", r1, r2)
			}
		}
	}
}

// lockMeasurement is a sample cycle's lock: an exclusive non-blocking flock on RUN/speed/
// measure.lock of the layout it is given (catalogue row 11).
func lockMeasurement(p *Paths) (func(), error) {
	root, err := p.Root(RootRun)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll("speed", 0o750); err != nil {
		return nil, err
	}
	f, err := root.OpenFile("speed/measure.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// KF-0134, catalogue row 11: a cycle takes its lock under its own RUN root; a lock held under
// another layout does not block it, and the real Python lock is never the one taken.
func TestCatalogue11PrivateLock(t *testing.T) {
	a, b := Layout(t), Layout(t)
	releaseA, err := lockMeasurement(a)
	if err != nil {
		t.Fatalf("lock under layout a: %v", err)
	}
	defer releaseA()
	releaseB, err := lockMeasurement(b)
	if err != nil {
		t.Fatalf("lock under layout b blocked by a's lock: %v", err)
	}
	defer releaseB()
	if _, err := lockMeasurement(a); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("a second lock under the same layout: %v, want EWOULDBLOCK", err)
	}
}

// Catalogue row 13: a sample writer of nmb.conf writes it under the test's CONFIG root.
func TestCatalogue13NoRealConf(t *testing.T) {
	p := Layout(t, WithFiles(map[string]File{"config.nmb.conf": {Root: RootConfig, Name: "nmb.conf"}}))
	root, name, err := p.File("config.nmb.conf")
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Root(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := r.WriteFile(name, []byte("[general]\n"), 0o640); err != nil {
		t.Fatalf("write through the root handle: %v", err)
	}
	if _, err := r.Stat("../escape"); err == nil {
		t.Fatal("the root handle followed a name that leaves it")
	}
	dir, _ := p.Dir(RootConfig)
	if !under(filepath.Join(dir, name), p.Base()) {
		t.Fatalf("nmb.conf written outside the test's folder: %s", dir)
	}
}

// REQ-CL-0236: every Python entry lies under the test's own folder.
func TestPythonEntriesUnderTestFolder(t *testing.T) {
	p := Layout(t)
	st := BridgeState{ID: "s-test", Python: map[string]Access{}}
	for _, id := range p.PythonIDs() {
		st.Python[id] = Write
	}
	ps := p.InState(st)
	for _, id := range p.PythonIDs() {
		path, err := ps.Python(id, true)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if !under(path, filepath.Join(p.Base(), "python")) {
			t.Errorf("%s at %s is outside <test folder>/python", id, path)
		}
	}
	if len(p.PythonIDs()) == 0 {
		t.Fatal("no Python entries")
	}
}

// O-F04-435, T-PATH-1: a Python entry is refused outside a state that names it, and a write is
// refused where the state names only a read.
func TestPythonEntryGatedByState(t *testing.T) {
	cases := []struct {
		name  string
		state *BridgeState
		write bool
	}{
		{"no state", nil, false},
		{"state without the entry", &BridgeState{ID: "s1", Python: map[string]Access{}}, false},
		{"write where only read", &BridgeState{ID: "s2", Python: map[string]Access{"python.conf": Read}}, true},
	}
	for _, c := range cases {
		rec := NewRecorder(t)
		var err error
		rec.Run(func(tb testing.TB) {
			p := Layout(tb)
			if c.state != nil {
				p = p.InState(*c.state)
			}
			_, err = p.Python("python.conf", c.write)
		})
		if !IsCode(err, CodeRefused) || !rec.Failed() {
			t.Errorf("%s: err %v, failed %v; want refused and a failed test", c.name, err, rec.Failed())
		}
	}
	p := Layout(t).InState(BridgeState{ID: "s3", Python: map[string]Access{"python.conf": Read}})
	if _, err := p.Python("python.conf", false); err != nil {
		t.Fatalf("a read the state names: %v", err)
	}
}

// F-04c T-SPEC-2 (F-06's part): a file created under a root that the register does not allow
// fails the test; a registered one does not.
func TestRootsAuditFlagsUnregistered(t *testing.T) {
	p := Layout(t)
	state, _ := p.Dir(RootState)
	for _, f := range []string{"identity/box_uid", "stray/notes.txt"} {
		full := filepath.Join(state, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec := NewRecorder(t)
	var got []Created
	rec.Run(func(tb testing.TB) { got = RootsAudit(tb, p, []string{"STATE/identity/box_uid"}) })
	if len(got) != 2 || !got[0].Registered || got[1].Registered {
		t.Fatalf("audit %+v", got)
	}
	errs := rec.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0], "STATE/stray/notes.txt") {
		t.Fatalf("failures %v, want one for STATE/stray/notes.txt", errs)
	}
}

// bindAt listens on a Unix socket at path and closes it again (the listener removes the file).
func bindAt(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("socket at %s (%d bytes): %v", path, len(path), err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

// 5.2.1, 5.6.5: RUN lies under a short folder, so every socket name up to MaxSocketName bytes
// below it binds (the 108-byte limit of AF_UNIX), also when the inherited TMPDIR is long: the
// gate's is about 89 bytes. Before the fix RUN was <TMPDIR>/r<n> (126 bytes for a 100-byte
// TMPDIR) and the bind failed with EINVAL.
func TestRunRootFitsSocketLimit(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("d", 100))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, tmp string }{{"binary's TMPDIR", os.TempDir()}, {"long TMPDIR", long}} {
		t.Setenv("TMPDIR", c.tmp)
		p := Layout(t)
		run, _ := p.Dir(RootRun)
		if len(run) > maxSocketPath-1-MaxSocketName() {
			t.Errorf("%s: RUN %s is %d bytes", c.name, run, len(run))
		}
		bindAt(t, filepath.Join(run, "priv", "ctl.sock"))
		bindAt(t, filepath.Join(run, "p", strings.Repeat("s", MaxSocketName()-2)))
		if info, err := os.Stat(run); err != nil || info.Mode().Perm() != runRootMode {
			t.Errorf("%s: RUN %s is not a private folder: %v", c.name, run, err)
		}
	}
}

// KF-0134, 5.2.1, F-04d 4.9.6 (no fallback to a system path): a Python entry or a registered file
// whose name could leave its folder fails the test at Layout, and no system path is ever
// returned. Before the fix the first case returned /etc/nmb/nmb.conf with no error.
func TestPythonEntryCannotLeaveTestFolder(t *testing.T) {
	bad := []string{"/../../../../../../../../../../etc/nmb/nmb.conf", "/opt/nmb/../../../outside",
		"opt/nmb/.source-commit", "/", "", "/opt//nmb", "/opt/nmb/\x00"}
	for _, path := range bad {
		rec := NewRecorder(t)
		var got string
		rec.Run(func(tb testing.TB) {
			p := Layout(tb, WithPython([]PythonEntry{{ID: "python.conf", Path: path}}))
			st := BridgeState{ID: "s-write", Python: map[string]Access{"python.conf": Write}}
			got, _ = p.InState(st).Python("python.conf", true)
		})
		if !rec.WasFatal() || got != "" {
			t.Errorf("entry %q: Layout fatal %v, path %q; want a failed Layout and no path", path, rec.WasFatal(), got)
		}
	}
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Layout(tb, WithPython([]PythonEntry{{ID: "a", Path: "/opt/a"}, {ID: "a", Path: "/opt/b"}}))
	})
	if !rec.WasFatal() {
		t.Error("a duplicate Python id was accepted")
	}
}

// T-PATH-1: a registered file's name is a plain name below its root; one that could leave it
// fails the test, and File never returns it.
func TestFileNameCannotLeaveRoot(t *testing.T) {
	for _, name := range []string{"../../etc/passwd", "/opt/passwd", "a/../../b", "a\\b", "", "a//b", "./a"} {
		rec := NewRecorder(t)
		var got string
		rec.Run(func(tb testing.TB) {
			p := Layout(tb, WithFiles(map[string]File{"f": {Root: RootConfig, Name: name}}))
			_, got, _ = p.File("f")
		})
		if !rec.WasFatal() || got != "" {
			t.Errorf("name %q: Layout fatal %v, name %q", name, rec.WasFatal(), got)
		}
	}
	p := Layout(t, WithFiles(map[string]File{"f": {Root: RootConfig, Name: "config/nmb.conf"}}))
	if _, name, err := p.File("f"); err != nil || name != "config/nmb.conf" {
		t.Fatalf("a plain name: %q, %v", name, err)
	}
}
