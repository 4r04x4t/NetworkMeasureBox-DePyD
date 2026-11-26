package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/statefile"
)

// B-R09 (KF-0290, KF-0267): a run folder that is missing, a link, a file, of another owner or
// of another mode is refused with one stderr line of codes and exit code 1; nothing is written
// to stdout and nothing is made, there or anywhere else (the tree is unchanged; TestMain fails
// the binary for anything left in the temporary folder).
func TestRunFolderRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, b *bed)
		want  string
	}{
		{"root missing", func(t *testing.T, b *bed) { removeAll(t, b.root) }, "RUN missing"},
		{"root is a link", func(t *testing.T, b *bed) { replaceByLink(t, b.root) }, "RUN bad_folder"},
		{"root writable by its group", func(t *testing.T, b *bed) { chmod(t, b.root, 0o775) }, "RUN bad_folder"},
		{"root writable by others", func(t *testing.T, b *bed) { chmod(t, b.root, 0o757) }, "RUN bad_folder"},
		{"root of another owner", func(_ *testing.T, b *bed) { b.uid++ }, "RUN wrong_owner"},
		{"folder missing", func(t *testing.T, b *bed) { removeAll(t, b.dir) }, "RUN/nmbd missing"},
		{"folder is a link", func(t *testing.T, b *bed) { replaceByLink(t, b.dir) }, "RUN/nmbd bad_folder"},
		{"folder is a file", func(t *testing.T, b *bed) { replaceByFile(t, b.dir) }, "RUN/nmbd bad_folder"},
		{"folder mode 0755", func(t *testing.T, b *bed) { chmod(t, b.dir, 0o755) }, "RUN/nmbd bad_folder"},
		{"folder mode 0770", func(t *testing.T, b *bed) { chmod(t, b.dir, 0o770) }, "RUN/nmbd bad_folder"},
		{"folder mode 0700", func(t *testing.T, b *bed) { chmod(t, b.dir, 0o700) }, "RUN/nmbd bad_folder"},
		{"folder mode 0757", func(t *testing.T, b *bed) { chmod(t, b.dir, 0o757) }, "RUN/nmbd bad_folder"},
	}
	for _, c := range cases {
		b := newBed(t)
		c.setup(t, b)
		before := parentTree(t, b)
		close(b.stopc) // a daemon that starts all the same stops at once, with exit code 0
		code := runBody(b.deps())
		want := "nmbd: run_dir_refused: " + c.want + "\n"
		if code != ExitFailure || b.errOut.String() != want || b.out.String() != "" {
			t.Errorf("%s: exit %d, stderr %q, stdout %q; want 1, %q", c.name, code, b.errOut.String(), b.out.String(), want)
		}
		if after := parentTree(t, b); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: the refused start changed the tree:\n%v\n%v", c.name, before, after)
		}
	}
}

// B-R09: the folder of another owner is refused (the rule names another uid than the folder's:
// a test cannot make a folder of another user without root).
func TestRunFolderOfAnotherOwnerRefused(t *testing.T) {
	b := newBed(t)
	f := b.folder()
	f.Rule.UID++
	d := b.deps()
	d.Folder = f
	close(b.stopc)
	if code := runBody(d); code != ExitFailure || b.errOut.String() != "nmbd: run_dir_refused: RUN/nmbd wrong_owner\n" {
		t.Fatalf("exit %d, stderr %q", code, b.errOut.String())
	}
}

func removeAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// replaceByLink puts a symbolic link to a good folder of the same shape in place of path.
func replaceByLink(t *testing.T, path string) {
	t.Helper()
	target := path + "-target"
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func replaceByFile(t *testing.T, path string) {
	t.Helper()
	removeAll(t, path)
	writeFile(t, path, "", markerMode)
}

// parentTree lists everything below the folder that holds the run root.
func parentTree(t *testing.T, b *bed) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(filepath.Dir(b.root), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, path+" "+info.Mode().String()+" "+sizeOf(info))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// B-R09: a second instance on the same folder exits 1 with already_running, writes no line and
// changes no file; the first runs on and stops cleanly.
func TestSecondInstanceRefused(t *testing.T) {
	b := newBed(t)
	done := b.start()
	before := b.tree()
	lines := b.out.String()
	second := b.deps()
	stopped := make(chan os.Signal)
	close(stopped) // a second instance that starts all the same stops at once
	second.Stop = stopped
	if code := runBody(second); code != ExitFailure || b.errOut.String() != "nmbd: already_running\n" {
		t.Fatalf("second instance: exit %d, stderr %q", code, b.errOut.String())
	}
	if !reflect.DeepEqual(b.tree(), before) || b.out.String() != lines {
		t.Fatal("the refused second instance wrote something")
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("first instance: exit %d", code)
	}
	if code := b.runOnce(); code != ExitOK {
		t.Fatalf("a start after the first stopped: exit %d", code)
	}
}

// recOps records every name the daemon opens, creates, renames or removes, and fails chosen
// calls (statefile's Ops seam).
type recOps struct {
	statefile.Ops
	mu      sync.Mutex
	roots   []string // paths given to Open
	names   []string // names given to the *at calls
	creates int      // Openat calls that create a file
	fail    map[string]error
	noSync  bool // fsync is not passed on (a test of many starts; the folder is not the subject)
}

func newRecOps() *recOps { return &recOps{Ops: statefile.SystemOps(), fail: map[string]error{}} }

func (r *recOps) note(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, name)
}

// failure returns the planted error of a call, if any.
func (r *recOps) failure(call string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fail[call]
}

func (r *recOps) Open(path string, flags int) (int, error) {
	r.mu.Lock()
	r.roots = append(r.roots, path)
	r.mu.Unlock()
	return r.Ops.Open(path, flags)
}

func (r *recOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	r.note(name)
	if flags&syscall.O_CREAT != 0 {
		r.mu.Lock()
		r.creates++
		r.mu.Unlock()
		if err := r.failure("openat"); err != nil {
			return -1, err
		}
	}
	return r.Ops.Openat(dirfd, name, flags, mode)
}

func (r *recOps) Write(fd int, p []byte) (int, error) {
	if err := r.failure("write"); err != nil {
		return 0, err
	}
	return r.Ops.Write(fd, p)
}

func (r *recOps) Fchown(fd int, uid, gid int) error {
	if err := r.failure("fchown"); err != nil {
		return err
	}
	return r.Ops.Fchown(fd, uid, gid)
}

func (r *recOps) Fchmod(fd int, mode uint32) error {
	if err := r.failure("fchmod"); err != nil {
		return err
	}
	return r.Ops.Fchmod(fd, mode)
}

func (r *recOps) Fsync(fd int) error {
	if err := r.failure("fsync"); err != nil {
		return err
	}
	if r.noSync {
		return nil
	}
	return r.Ops.Fsync(fd)
}

func (r *recOps) Renameat(dirfd int, from, to string) error {
	r.note(from)
	r.note(to)
	if err := r.failure("renameat"); err != nil {
		return err
	}
	return r.Ops.Renameat(dirfd, from, to)
}

func (r *recOps) Unlinkat(dirfd int, name string) error {
	r.note(name)
	if err := r.failure("unlinkat"); err != nil {
		return err
	}
	return r.Ops.Unlinkat(dirfd, name)
}

// The names the daemon may use below its folder handle (brief 3.4): the two markers, the control
// socket and statefile's temporary names of the three.
var allowedName = regexp.MustCompile(`^(nmbd|run\.json|starts\.json|ctl\.sock|\.(run\.json|starts\.json|ctl\.sock)\.[0-9]{1,10}\.[0-9a-f]{16}\.tmp)$`)

// B-R09, B-R10: every path the daemon opens is the run root, and every name it opens, creates,
// renames or removes below the checked handles is one of the names of brief 3.4. Nothing is
// opened by a path of its own making.
func TestEveryNameIsBelowTheRunFolder(t *testing.T) {
	b := newBed(t)
	rec := newRecOps()
	b.ops = rec
	for run := 0; run < 3; run++ {
		if code := b.runOnce(); code != ExitOK {
			t.Fatalf("exit %d", code)
		}
	}
	if len(rec.roots) != 3 {
		t.Fatalf("Open called %d times, want once per start", len(rec.roots))
	}
	for _, p := range rec.roots {
		if p != b.root {
			t.Errorf("opened by path: %s", p)
		}
	}
	if len(rec.names) == 0 {
		t.Fatal("the recorder saw no name: the test proves nothing")
	}
	for _, n := range rec.names {
		if !allowedName.MatchString(n) || strings.Contains(n, "/") {
			t.Errorf("name outside brief 3.4: %q", n)
		}
	}
}
