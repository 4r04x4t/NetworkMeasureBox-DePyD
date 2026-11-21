package statefile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// RT-1043b2a: the kernel's random source is the only one (kernrand has no fallback), so both
// callers of Ops.Random must stop when it fails: the error is ReasonIO with the cause in it,
// no temporary name is made from bytes that are not random, and nothing in the folder is
// created or changed.

// A write whose random bytes fail: no temporary file, no new file, the old file as it was,
// and not one call that creates or renames anything.
func TestWriteAtomicRandomFails(t *testing.T) {
	f := newFixture(t)
	if err := f.dir.WriteAtomic("keep.json", []byte(`{"v":1}`), fileRule()); err != nil {
		t.Fatal(err)
	}
	before := names(t, f.path)
	for _, errno := range []syscall.Errno{syscall.ENOSYS, syscall.EPERM, syscall.EAGAIN} {
		ops := &failOps{failOp: "random", failNth: 1, errno: errno, dirfd: f.dir.fd}
		d := withOps(f.dir, ops)
		for _, name := range []string{"keep.json", "new.json"} {
			ops.counts = nil
			err := d.WriteAtomic(name, []byte(`{"v":2}`), fileRule())
			wantReason(t, err, ReasonIO)
			if !errors.Is(err, errno) {
				t.Errorf("%s, %v: error %v does not carry the cause", name, errno, err)
			}
			if ops.count("create") != 0 || ops.count("rename") != 0 || ops.count("write") != 0 {
				t.Errorf("%s, %v: the write went on after the failed random read: %v", name, errno, ops.counts)
			}
		}
	}
	if after := names(t, f.path); strings.Join(after, " ") != strings.Join(before, " ") {
		t.Fatalf("the folder holds %v, before the failed writes %v", after, before)
	}
	if got, err := os.ReadFile(filepath.Join(f.path, "keep.json")); err != nil || !bytes.Equal(got, []byte(`{"v":1}`)) { // #nosec G304 -- the test's own throwaway file
		t.Fatalf("the old file is %q, %v", got, err)
	}
}

// A listening socket whose random bytes fail: no socket under any name, and a socket of an
// earlier run stays the one it was.
func TestListenUnixRandomFails(t *testing.T) {
	f := newFixture(t)
	old, e, err := f.dir.ListenUnix("old.sock", 0o660, AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	before := names(t, f.path)
	ops := &failOps{failOp: "random", failNth: 1, errno: syscall.ENOSYS, dirfd: f.dir.fd}
	d := withOps(f.dir, ops)
	for _, name := range []string{"old.sock", "ctl.sock"} {
		ops.counts = nil
		ln, _, err := d.ListenUnix(name, 0o660, AnyGroup)
		if ln != nil {
			_ = ln.Close()
			t.Fatalf("%s: a listener was made without random bytes", name)
		}
		wantReason(t, err, ReasonIO)
		if !errors.Is(err, syscall.ENOSYS) {
			t.Errorf("%s: error %v does not carry the cause", name, err)
		}
		if ops.count("rename") != 0 {
			t.Errorf("%s: a rename after the failed random read", name)
		}
	}
	if after := names(t, f.path); strings.Join(after, " ") != strings.Join(before, " ") {
		t.Fatalf("the folder holds %v, before the failed calls %v", after, before)
	}
	if got, err := f.dir.Lstat("old.sock"); err != nil || got.Ino != e.Ino {
		t.Fatalf("the old socket is %+v (%v), was inode %d", got, err, e.Ino)
	}
}
