package statefile

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"nmb/internal/testbed/tier"
)

// The folder thread (O-F04-425 "fchdir plus a relative name"): a socket is made with the exact
// mode in a folder whose path is far longer than sun_path's 108 bytes, reached by its name
// through the checked descriptor, and described by lstat; the process's working folder does
// not change; a link at the socket name and a socket of another owner are refused before any
// connection.
func TestFolderThreadSockets(t *testing.T) {
	f := newFixture(t)
	deep, d := deepFolder(t, f)
	cwd, _ := os.Getwd()
	ln, e, err := d.ListenUnix("ctl.sock", 0o660, AnyGroup)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer func() { _ = ln.Close() }()
	if e.Type != TypeSocket || e.Mode != 0o660 {
		t.Fatalf("socket entry %+v", e)
	}
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = c.Write([]byte("ok"))
			_ = c.Close()
		}
	}()
	c, err := d.DialUnix("ctl.sock", me())
	if err != nil {
		t.Fatalf("DialUnix: %v", err)
	}
	buf := make([]byte, 2)
	if _, err := c.Read(buf); err != nil || string(buf) != "ok" {
		t.Fatalf("read %q, %v", buf, err)
	}
	_ = c.Close()
	if now, _ := os.Getwd(); now != cwd {
		t.Fatalf("the working folder moved to %s", now)
	}
	if got, err := d.Lstat("ctl.sock"); err != nil || got.Type != TypeSocket || got.Ino != e.Ino {
		t.Fatalf("Lstat %+v, %v", got, err)
	}
	refusedDials(t, d, deep)
}

// deepFolder is a folder four levels below the fixture, its path over 120 bytes long.
func deepFolder(t *testing.T, f fixture) (string, *Dir) {
	t.Helper()
	deep := f.path
	for i := 0; i < 4; i++ {
		deep = filepath.Join(deep, strings.Repeat("d", 40))
		mkdirMode(t, deep, 0o750)
	}
	if len(deep) < 120 {
		t.Fatalf("the test folder is only %d bytes long", len(deep))
	}
	return deep, openDeep(t, f)
}

// refusedDials: another owner, a link at the name and a missing name are refused before any
// connection, and no temporary socket name is left.
func refusedDials(t *testing.T, d *Dir, deep string) {
	t.Helper()
	_, err := d.DialUnix("ctl.sock", someoneElse())
	wantReason(t, err, ReasonWrongOwner)
	if err := os.Symlink(filepath.Join(deep, "ctl.sock"), filepath.Join(deep, "link.sock")); err != nil {
		t.Fatal(err)
	}
	_, err = d.DialUnix("link.sock", me())
	wantReason(t, err, ReasonNotRegular)
	_, err = d.DialUnix("none.sock", me())
	wantReason(t, err, ReasonMissing)
	if n := names(t, deep); len(n) != 2 {
		t.Fatalf("folder holds %v: a temporary socket name was left", n)
	}
}

func openDeep(t *testing.T, f fixture) *Dir {
	t.Helper()
	d := f.dir
	for i := 0; i < 4; i++ {
		sub, err := d.Sub(strings.Repeat("d", 40), compRule())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		d = sub
	}
	return d
}

// A socket made over a stale one replaces it in one step; a mode writable by others is refused.
func TestListenReplacesStaleSocket(t *testing.T) {
	f := newFixture(t)
	first, e1, err := f.dir.ListenUnix("ctl.sock", 0o660, AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close() // a crashed run leaves the socket file behind
	second, e2, err := f.dir.ListenUnix("ctl.sock", 0o600, int64(os.Getegid()))
	if err != nil {
		t.Fatalf("over a stale socket: %v", err)
	}
	defer func() { _ = second.Close() }()
	if e1.Ino == e2.Ino || e2.Mode != 0o600 {
		t.Fatalf("stale socket not replaced: %+v then %+v", e1, e2)
	}
	_, _, err = f.dir.ListenUnix("open.sock", 0o666, AnyGroup)
	wantReason(t, err, ReasonBadRule)
	var st syscall.Stat_t
	if err := syscall.Lstat(filepath.Join(f.path, "open.sock"), &st); err == nil {
		t.Fatal("a refused socket was made")
	}
}

// The socket's client group (F-04c 3.10.1: mode 0660, group the allowed client group; review
// round 1): set by name on the folder thread before the rename (through the seam, since the
// gate's user namespace maps one group only), and a socket whose lstat does not show the group or
// the mode is refused and its temporary name removed. With a second group of the test user the
// kernel case runs as well.
func TestSocketModeAndGroup(t *testing.T) {
	f := newFixture(t)
	gid := foreignGID(t)
	g := newGroupOps(gid)
	ln, e, err := withOps(f.dir, g).ListenUnix("ctl.sock", 0o660, gid)
	if err != nil {
		t.Fatalf("ListenUnix with the client group: %v", err)
	}
	_ = ln.Close()
	want := []string{fmt.Sprintf("lchown -1 %d", gid), "chmod 0660", "rename"}
	if got := g.recorded(); !slices.Equal(got, want) || int64(e.GID) != gid || e.Mode != 0o660 {
		t.Fatalf("calls %v, entry %+v; want %v", got, e, want)
	}
	for what, change := range map[string]func(*groupOps){
		"lying-lchown": func(g *groupOps) { g.lie = true },
		"mode-not-set": func(g *groupOps) { g.keepMode = true },
	} {
		bad := newGroupOps(gid)
		change(bad)
		_, _, err := withOps(f.dir, bad).ListenUnix("bad.sock", 0o660, gid)
		wantReason(t, err, ReasonBadMode)
		if slices.Contains(bad.recorded(), "rename") {
			t.Fatalf("%s: a refused socket was renamed into place", what)
		}
	}
	if n := names(t, f.path); !slices.Equal(n, []string{"ctl.sock"}) {
		t.Fatalf("the folder holds %v", n)
	}
	t.Run("kernel-group", func(t *testing.T) { socketSecondGroup(t, f) })
}

func socketSecondGroup(t *testing.T, f fixture) {
	other := int64(-1)
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if g != os.Getegid() && g != 65534 {
			other = int64(g)
			break
		}
	}
	if other < 0 {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNoSubordinateIDs,
			"no second group of the test user is mapped (the seam case above proves the lchown)")
	}
	ln, e, err := f.dir.ListenUnix("group.sock", 0o660, other)
	if err != nil {
		t.Fatalf("ListenUnix with group %d: %v", other, err)
	}
	defer func() { _ = ln.Close() }()
	if st := stat(t, filepath.Join(f.path, "group.sock")); int64(st.Gid) != other || int64(e.GID) != other {
		t.Fatalf("socket group %d, entry %+v, want %d", st.Gid, e, other)
	}
}

// The folder thread leaves the folder before it ends (FIX-statususers). A locked goroutine that
// ends on the main thread parks that thread for the life of the process instead of ending it,
// so whatever thread runs the body must be back in its old working folder when the body returns.
// This checks it on the thread itself, the way the main thread would be left.
func TestFolderThreadLeavesTheFolder(t *testing.T) {
	f := newFixture(t)
	type seen struct {
		inside, after string
		err           error
	}
	got := make(chan seen, 1)
	go func() {
		runtime.LockOSThread() // the thread ends with this goroutine
		var s seen
		before, err := syscall.Getwd()
		if err != nil {
			got <- seen{err: err}
			return
		}
		s.err = f.dir.onFolderThread(func() error {
			var err error
			s.inside, err = syscall.Getwd()
			return err
		})
		if s.after, err = syscall.Getwd(); err == nil && s.after != before {
			s.err = fmt.Errorf("the thread stayed in %s, it started in %s", s.after, before)
		} else if err != nil {
			s.err = err
		}
		got <- s
	}()
	s := <-got
	if s.err != nil {
		t.Fatal(s.err)
	}
	if s.inside != f.path {
		t.Fatalf("inside the body the working folder is %s, want %s", s.inside, f.path)
	}
}

// openPath is the kernel's O_PATH on this architecture.
func TestOpenPathIsOPath(t *testing.T) {
	if openPath != unix.O_PATH {
		t.Fatalf("openPath %#x, O_PATH %#x", openPath, unix.O_PATH)
	}
}
