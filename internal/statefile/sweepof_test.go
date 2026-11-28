package statefile

import (
	"os"
	"path/filepath"
	"testing"
)

// KF-0508: SweepOf removes the stale temporary files of the one name and nothing else: not the
// temporary file of another name (another writer of a shared folder, whose write may be under
// way), not a name that only begins like it, not the file itself; a link of such a name is
// removed itself and what it points to stays; at most MaxSweep go per call.
func TestSweepOfOneNameOnly(t *testing.T) {
	f := newFixture(t)
	rnd := func(b byte) [tempRandBytes]byte { return [tempRandBytes]byte{b} }
	own := []string{tempName("usage.json", 4242, rnd(1)), tempName("usage.json", 1, rnd(2))}
	other := []string{
		tempName("outage-state.json", 4242, rnd(3)), // another writer's
		tempName("usage.json.5", 7, rnd(4)),         // a longer name: ".usage.json.5.7.<hex>.tmp"
		tempName("xusage.json", 7, rnd(5)),
		"usage.json", ".usage.json.tmp", ".usage.json.12." + "0123456789abcdeg" + ".tmp",
	}
	for _, n := range append(append([]string{}, own...), other...) {
		touch(t, filepath.Join(f.path, n))
	}
	target := filepath.Join(t.TempDir(), "target")
	touch(t, target)
	link := tempName("usage.json", 9, rnd(6))
	if err := os.Symlink(target, filepath.Join(f.path, link)); err != nil {
		t.Fatal(err)
	}
	res, err := f.dir.SweepOf("usage.json")
	if err != nil || res.Removed != len(own)+1 || res.More {
		t.Fatalf("SweepOf: %+v, %v; want %d removed", res, err, len(own)+1)
	}
	for _, n := range append(own, link) {
		if _, err := os.Lstat(filepath.Join(f.path, n)); !os.IsNotExist(err) {
			t.Errorf("%s was left (%v)", n, err)
		}
	}
	for _, n := range other {
		if _, err := os.Lstat(filepath.Join(f.path, n)); err != nil {
			t.Errorf("%s was taken away: %v", n, err)
		}
	}
	if _, err := os.Lstat(target); err != nil {
		t.Errorf("the link's target was taken away: %v", err)
	}
	_, err = f.dir.SweepOf("../usage.json")
	wantReason(t, err, ReasonBadName)
}

// SweepOf keeps Sweep's bound, and leaves the temporary file of a write this handle has under way.
func TestSweepOfBoundedAndNotInFlight(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < MaxSweep+3; i++ {
		touch(t, filepath.Join(f.path, tempName("usage.json", 100+i, [tempRandBytes]byte{byte(i)})))
	}
	res, err := f.dir.SweepOf("usage.json")
	if err != nil || res.Removed != MaxSweep || !res.More {
		t.Fatalf("first sweep: %+v, %v", res, err)
	}
	ops := &failOps{dirfd: f.dir.fd}
	d := withOps(f.dir, ops)
	ops.after = func(op string) {
		if op != "write" {
			return
		}
		if res, err := d.SweepOf("usage.json"); err != nil || res.Removed != 3 {
			t.Errorf("the sweep during the write: %+v, %v; want the 3 stale ones", res, err)
		}
	}
	if err := d.WriteAtomic("usage.json", []byte("{}"), fileRule()); err != nil {
		t.Fatalf("a write with a SweepOf between its steps: %v", err)
	}
}
