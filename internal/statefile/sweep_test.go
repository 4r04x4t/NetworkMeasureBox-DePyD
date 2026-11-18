package statefile

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

// killFolder is the component folder the killed child writes in; the parent finds it by name
// below the child's private folders.
const killFolder = "c03kill"

// T-FILE-1, T-C03-45 and T-C03-77 (O-F04-343): a writer killed (SIGKILL) after each step of the
// atomic write never leaves a partial file: the name holds the old or the new content, whole; a
// temporary file left by the kill is removed by the next start's sweep; a temporary-looking file
// of another component's folder is not touched.
func TestKilledWriterThenSweep(t *testing.T) {
	for _, point := range []string{"create", "write", "fsync", "rename", "dirsync"} {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			res := host.ReExec(t, "killed-writer", killedWriter, host.KillAt("after-"+point), host.WithTmp(dir))
			if !res.Killed {
				t.Fatalf("the child was not killed at %s: %s\n%s", point, res.ExitText(), res.Stderr)
			}
			checkAfterKill(t, dir, point)
		})
	}
}

// killedWriter runs in the child: an old file, then a new write that reports each step as a
// point, where the parent kills it.
func killedWriter(tb testing.TB) {
	t, ok := tb.(*testing.T)
	if !ok {
		tb.Fatal("not a *testing.T")
		return
	}
	p := host.Layout(t)
	statePath, _ := p.Dir(host.RootState)
	f := fixtureAt(t, p, statePath, killFolder)
	other := filepath.Join(statePath, "other")
	mkdirMode(t, other, 0o750)
	planted := tempName("x.json", 7, [tempRandBytes]byte{9})
	if err := os.WriteFile(filepath.Join(other, planted), []byte("other's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.dir.WriteAtomic("box.json", []byte(`{"v":"old"}`), fileRule()); err != nil {
		t.Fatal(err)
	}
	ops := &failOps{dirfd: f.dir.fd, after: func(op string) { host.Point("after-" + op) }}
	_ = withOps(f.dir, ops).WriteAtomic("box.json", []byte(`{"v":"new"}`), fileRule())
	host.Point("after-dirsync") // reached only if the folder sync point did not kill
}

func checkAfterKill(t *testing.T, dir, point string) {
	t.Helper()
	path := findFolder(t, dir, killFolder)
	statePath := filepath.Dir(path)
	renamed := point == "rename" || point == "dirsync"
	got, err := os.ReadFile(filepath.Join(path, "box.json")) // #nosec G304 -- the killed child's throwaway file
	if err != nil {
		t.Fatalf("after a kill at %s the file is gone: %v", point, err)
	}
	s := string(got)
	if s != `{"v":"old"}` && s != `{"v":"new"}` || renamed && s != `{"v":"new"}` {
		t.Fatalf("after a kill at %s the file holds %q", point, s)
	}
	wantRemoved := 1
	if renamed {
		wantRemoved = 0
	}
	if res, err := sweepAt(t, statePath); err != nil || res.Removed != wantRemoved || res.More {
		t.Fatalf("sweep after a kill at %s: %+v, %v; want %d removed", point, res, err, wantRemoved)
	}
	if n := names(t, path); !slices.Equal(n, []string{"box.json"}) {
		t.Fatalf("after the sweep the folder holds %v", n)
	}
	if n := names(t, filepath.Join(statePath, "other")); len(n) != 1 {
		t.Fatalf("the sweep touched another component's folder: %v", n)
	}
}

// sweepAt is the next start: the killed component's folder opened through its root, swept.
func sweepAt(t *testing.T, statePath string) (SweepResult, error) {
	t.Helper()
	root, err := OpenRoot("STATE", statePath, rootRule())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	d, err := root.Sub(killFolder, compRule())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	return d.Sweep()
}

func findFolder(t *testing.T, dir, name string) string {
	t.Helper()
	var found string
	_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() && e.Name() == name {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	if found == "" {
		t.Fatalf("the child's folder %s was not found", name)
	}
	return found
}

// T-C03-77: at most 64 removals per start, the rest at the next; only names of the exact
// pattern; a link with a temporary name is removed itself (its target stays); a folder with a
// temporary name stays.
func TestSweepBoundedAndExact(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < MaxSweep+6; i++ {
		touch(t, filepath.Join(f.path, tempName("box.json", 100+i, [tempRandBytes]byte{byte(i)})))
	}
	keep := []string{".x.tmp", ".box.json.1.0123456789ABCDEF.tmp", ".box.json.12345678901.0123456789abcdef.tmp",
		".Box.json.1.0123456789abcdef.tmp", "box.json.1.0123456789abcdef.tmp", ".box.json.1.0123456789abcdef.tmpx",
		"box.json"}
	for _, k := range keep {
		touch(t, filepath.Join(f.path, k))
	}
	target := filepath.Join(f.paths.Base(), "target")
	touch(t, target)
	linkName := tempName("link", 1, [tempRandBytes]byte{0xff})
	if err := os.Symlink(target, filepath.Join(f.path, linkName)); err != nil {
		t.Fatal(err)
	}
	folderName := tempName("folder", 2, [tempRandBytes]byte{0xfe})
	mkdirMode(t, filepath.Join(f.path, folderName), 0o700)
	first, err := f.dir.Sweep()
	if err != nil || first.Removed != MaxSweep || !first.More {
		t.Fatalf("first sweep %+v, %v; want %d removed and more", first, err, MaxSweep)
	}
	second, err := f.dir.Sweep()
	if err != nil || second.Removed != 7 || second.More {
		t.Fatalf("second sweep %+v, %v; want the other 7 (6 files and the link)", second, err)
	}
	left := names(t, f.path)
	for _, k := range append(keep, folderName) {
		if !slices.Contains(left, k) {
			t.Fatalf("the sweep removed %q", k)
		}
	}
	if len(left) != len(keep)+1 {
		t.Fatalf("left %v", left)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("the link's target was removed")
	}
}

// The sweep pattern at its edges (review round 2, security minor 3): a stem of 64 bytes matches,
// 65 do not (a folder entry is input from whoever can write the folder); a pid of 10 digits
// matches, 11 do not; the random part is exactly 16 lower-case hex digits.
func TestTempNamePatternEdges(t *testing.T) {
	hex16 := "0123456789abcdef"
	cases := map[string]bool{
		"." + strings.Repeat("a", 64) + ".1." + hex16 + ".tmp": true,
		"." + strings.Repeat("a", 65) + ".1." + hex16 + ".tmp": false,
		".a.1234567890." + hex16 + ".tmp":                      true,
		".a.12345678901." + hex16 + ".tmp":                     false,
		".a.1." + hex16[:15] + ".tmp":                          false,
		".a.1." + hex16 + "0.tmp":                              false,
		"." + strings.Repeat("a.", 32) + "1." + hex16 + ".tmp": true, // 64 bytes of stem with dots
	}
	for name, want := range cases {
		if got := isTempName(name); got != want {
			t.Fatalf("isTempName(%q) = %v, want %v", name, got, want)
		}
	}
	f := newFixture(t)
	long := "." + strings.Repeat("a", 65) + ".1." + hex16 + ".tmp"
	touch(t, filepath.Join(f.path, long))
	if res, err := f.dir.Sweep(); err != nil || res.Removed != 0 {
		t.Fatalf("a 65-byte stem was swept: %+v, %v", res, err)
	}
}

// O-F04-343 with a write in progress (review round 2, security minor 2): a Sweep of the same
// handle while a WriteAtomic or a ListenUnix is between its create and its rename leaves their
// temporary names, so the write and the socket succeed; a stale name of the same pattern is
// still removed.
func TestSweepLeavesWritesInFlight(t *testing.T) {
	f := newFixture(t)
	touch(t, filepath.Join(f.path, tempName("stale.json", 7, [tempRandBytes]byte{7})))
	var swept []SweepResult
	ops := &failOps{dirfd: f.dir.fd}
	d := withOps(f.dir, ops)
	ops.after = func(op string) {
		if op == "write" {
			res, err := d.Sweep()
			if err != nil {
				t.Errorf("Sweep: %v", err)
			}
			swept = append(swept, res)
		}
	}
	if err := d.WriteAtomic("box.json", []byte("{}"), fileRule()); err != nil {
		t.Fatalf("a write with a Sweep between its steps: %v", err)
	}
	if len(swept) != 1 || swept[0].Removed != 1 {
		t.Fatalf("the sweep during the write: %+v, want the stale name only", swept)
	}
	sock := &bindHook{failOps: &failOps{}}
	sd := withOps(f.dir, sock)
	sock.after = func() {
		if res, err := sd.Sweep(); err != nil || res.Removed != 0 {
			t.Errorf("the sweep during the bind: %+v, %v", res, err)
		}
	}
	ln, _, err := sd.ListenUnix("ctl.sock", 0o660, AnyGroup)
	if err != nil {
		t.Fatalf("a socket with a Sweep after its bind: %v", err)
	}
	_ = ln.Close()
}

// bindHook calls after once the socket's temporary name is bound.
type bindHook struct {
	*failOps
	after func()
}

func (b *bindHook) Bind(fd int, name string) error {
	err := b.failOps.Bind(fd, name)
	b.after()
	return err
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The sweep reads the folder through its descriptor: a failing read of the entries is an error,
// not a silent "nothing to do".
func TestSweepReportsFailure(t *testing.T) {
	f := newFixture(t)
	d := withOps(f.dir, direntFail{})
	_, err := d.Sweep()
	wantReason(t, err, ReasonIO)
}

type direntFail struct{ systemOps }

func (direntFail) ReadDirent(int, []byte) (int, error) { return 0, syscall.EIO }
