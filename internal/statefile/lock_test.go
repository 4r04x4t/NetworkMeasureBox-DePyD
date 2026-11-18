package statefile

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

// T-FILE-1, the measurement-lock half (F-04c 3.9.1 exception (2); review round 1): Python's
// measurement lock is opened read-only, never created and never read; a link, a FIFO, a file of
// another owner and a file with two links are refused; the lock is exclusive between holders.
func TestMeasurementLock(t *testing.T) {
	f := newFixture(t)
	_, err := f.dir.OpenLock("speedtest.lock", me())
	wantReason(t, err, ReasonMissing)
	if n := names(t, f.path); len(n) != 0 {
		t.Fatalf("a missing lock was created: %v", n)
	}
	lock := filepath.Join(f.path, "speedtest.lock")
	if err := os.WriteFile(lock, []byte("not read"), 0o444); err != nil { // #nosec G306 -- read-only on purpose: OpenLock asks for no write access
		t.Fatal(err)
	}
	ops := &failOps{}
	first, err := withOps(f.dir, ops).OpenLock("speedtest.lock", me())
	if err != nil {
		t.Fatalf("OpenLock: %v", err)
	}
	defer func() { _ = first.Close() }()
	second, err := f.dir.OpenLock("speedtest.lock", me())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if err := first.TryLock(); err != nil {
		t.Fatalf("TryLock: %v", err)
	}
	wantReason(t, second.TryLock(), ReasonBusy)
	if err := first.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := second.TryLock(); err != nil {
		t.Fatalf("after Unlock: %v", err)
	}
	if ops.count("read") != 0 {
		t.Fatalf("the lock file was read %d times", ops.count("read"))
	}
	_, err = f.dir.OpenLock("speedtest.lock", someoneElse())
	wantReason(t, err, ReasonWrongOwner)
	lockRefusals(t, f, lock)
}

// lockRefusals: a link to a good lock, a second name of it, and a FIFO (which does not block).
func lockRefusals(t *testing.T, f fixture, lock string) {
	t.Helper()
	if err := os.Symlink(lock, filepath.Join(f.path, "link.lock")); err != nil {
		t.Fatal(err)
	}
	_, err := f.dir.OpenLock("link.lock", me())
	wantReason(t, err, ReasonNotRegular)
	if err := os.Link(lock, filepath.Join(f.path, "second.lock")); err != nil {
		t.Fatal(err)
	}
	_, err = f.dir.OpenLock("speedtest.lock", me())
	wantReason(t, err, ReasonNotRegular)
	ctx := tier.RealDeadline(t, 10*time.Second)
	if err := syscall.Mkfifo(filepath.Join(f.path, "fifo.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = f.dir.OpenLock("fifo.lock", me())
	wantReason(t, err, ReasonNotRegular)
	if ctx.Err() != nil {
		t.Fatal("the FIFO blocked")
	}
	_, err = f.dir.OpenLock("../speedtest.lock", me())
	wantReason(t, err, ReasonBadName)
}
