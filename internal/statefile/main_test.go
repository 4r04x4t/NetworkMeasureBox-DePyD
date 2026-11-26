package statefile

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// me is the test's own user: the owner every folder and file of host.Layout has.
func me() uint32 { return uint32(os.Getuid()) } // #nosec G115 -- a uid fits uint32

// someoneElse is a uid that owns nothing here: a rule that expects it sees "another owner".
func someoneElse() uint32 { return me() + 1 }

// rootRule is the rule of a host.Layout root (owner the test user, 0750).
func rootRule() DirRule { return DirRule{UID: me(), GID: AnyGroup} }

// compRule is the rule of a component folder: owner the test user, 0750, persistent.
func compRule() DirRule { return DirRule{UID: me(), GID: AnyGroup, Mode: 0o750, Persistent: true} }

// fileRule is a 0600 file of the test user with a 4 KiB limit.
func fileRule() FileRule { return FileRule{UID: me(), GID: AnyGroup, Mode: 0o600, MaxBytes: 4 << 10} }

// fixture is a component folder "speed" in the STATE root of a throwaway layout, opened through
// the checked root; it returns the folder, its path (for the test's own inspection only) and the
// root.
type fixture struct {
	root, dir *Dir
	path      string
	paths     *host.Paths
}

// newFixtureB is the component folder of a benchmark.
func newFixtureB(b *testing.B) *Dir {
	b.Helper()
	p := host.Layout(b)
	statePath, err := p.Dir(host.RootState)
	if err != nil {
		b.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(statePath, "speed"), 0o750); err != nil {
		b.Fatal(err)
	}
	root, err := OpenRoot("STATE", statePath, rootRule())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = root.Close() })
	d, err := root.Sub("speed", compRule())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = d.Close() })
	return d
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	p := host.Layout(t)
	statePath, err := p.Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	return fixtureAt(t, p, statePath, "speed")
}

func fixtureAt(t *testing.T, p *host.Paths, rootPath, comp string) fixture {
	t.Helper()
	path := filepath.Join(rootPath, comp)
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o750); err != nil { // #nosec G302 -- a test folder gets a component folder's mode
		t.Fatal(err)
	}
	root, err := OpenRoot("STATE", rootPath, rootRule())
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d, err := root.Sub(comp, compRule())
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return fixture{root: root, dir: d, path: path, paths: p}
}

// withOps returns a copy of d that uses ops (the test's form of F-06's FailFS).
func withOps(d *Dir, ops Ops) *Dir {
	return &Dir{fd: d.fd, label: d.label, rule: d.rule, ops: ops}
}

// wantReason fails the test unless err is an *Error with the reason.
func wantReason(t *testing.T, err error, want Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Reason != want {
		t.Fatalf("error %v, want reason %s", err, want)
	}
}

// names lists the entries of a folder, for the test's inspection.
func names(t *testing.T, path string) []string {
	t.Helper()
	es, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// failOps is the test's FailFS (F-06 names fakesys.FailFS; F-06a does not have it yet): it fails
// the n-th call (from 1) of one operation with an errno, and can report a point after a call.
type failOps struct {
	systemOps
	mu      sync.Mutex
	failOp  string
	failNth int
	errno   syscall.Errno
	counts  map[string]int
	after   func(op string)
	rnd     []byte
	dirfd   int
}

func (f *failOps) hit(op string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.counts == nil {
		f.counts = map[string]int{}
	}
	f.counts[op]++
	if op == f.failOp && f.counts[op] == f.failNth {
		return f.errno
	}
	return nil
}

func (f *failOps) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[op]
}

func (f *failOps) done(op string) {
	if f.after != nil {
		f.after(op)
	}
}

func (f *failOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	op := "openat"
	if flags&syscall.O_CREAT != 0 && flags&syscall.O_APPEND == 0 {
		op = "create"
	}
	if err := f.hit(op); err != nil {
		return -1, err
	}
	fd, err := f.systemOps.Openat(dirfd, name, flags, mode)
	f.done(op)
	return fd, err
}

func (f *failOps) Write(fd int, p []byte) (int, error) {
	if err := f.hit("write"); err != nil {
		return 0, err
	}
	n, err := f.systemOps.Write(fd, p)
	f.done("write")
	return n, err
}

func (f *failOps) Fchmod(fd int, mode uint32) error {
	if err := f.hit("fchmod"); err != nil {
		return err
	}
	return f.systemOps.Fchmod(fd, mode)
}

func (f *failOps) Fsync(fd int) error {
	op := "fsync"
	if fd == f.dirfd {
		op = "dirsync"
	}
	if err := f.hit(op); err != nil {
		return err
	}
	err := f.systemOps.Fsync(fd)
	f.done(op)
	return err
}

func (f *failOps) Renameat(dirfd int, from, to string) error {
	if err := f.hit("rename"); err != nil {
		return err
	}
	err := f.systemOps.Renameat(dirfd, from, to)
	f.done("rename")
	return err
}

func (f *failOps) Close(fd int) error {
	if err := f.hit("close"); err != nil {
		_ = f.systemOps.Close(fd)
		return err
	}
	return f.systemOps.Close(fd)
}

// Random fails as the kernel's source would (operation "random"), gives the fixed bytes rnd,
// or reads the real source.
func (f *failOps) Random(p []byte) error {
	if err := f.hit("random"); err != nil {
		return err
	}
	if f.rnd != nil {
		copy(p, f.rnd)
		return nil
	}
	return f.systemOps.Random(p)
}
