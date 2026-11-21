package routerd

import (
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/redact"
	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// The tests of finding 7 of the second check of RT-1043b1 (B-R11): with a boot id, a start
// that was killed must never be passed over when the next start decides whether the run
// before it stopped cleanly. The start is therefore counted right after the lock, before the
// one slow step (building the scrubber).

// startReasons are the values of every component_start line, in order.
func (b *bed) startReasons() []map[string]any {
	b.t.Helper()
	var out []map[string]any
	for _, l := range b.lines() {
		if l["event"] == "component_start" {
			out = append(out, values(b.t, l))
		}
	}
	return out
}

// B-R11, finding 7: the start is counted before the scrubber is built. When the scrubber is
// asked for, starts.json and run.json already name this start; a start that is killed in that
// step (here: a panic there, exit code 70, no line at all) has left both, and the start after
// it says unknown and counts one unclean run, although the run before the killed one stopped
// cleanly. Planted: the markers written after the scrubber is built (the old order): the
// third start then says "clean" across the killed one.
func TestStartIsCountedBeforeTheSlowStep(t *testing.T) {
	b := newBed(t)
	if code := b.runOnce(); code != ExitOK {
		t.Fatalf("the first run: exit %d", code)
	}
	b.out.reset()
	d := b.deps()
	d.Scrubber = nil
	d.Pid = testPid + 1
	asked := 0
	d.buildScrubber = func() (*redact.Scrubber, error) {
		asked++
		run, starts := b.readMarker(runName), b.readMarker(startsName)
		if run["pid"] != float64(testPid+1) || run["stop"] != nil || starts["pid"] != float64(testPid+1) || starts["starts"] != float64(2) {
			t.Errorf("when the scrubber is built the markers are run %v, starts %v: this start is not counted yet", run, starts)
		}
		panic("killed while the scrubber is built")
	}
	if code := b.wait(b.launch(d)); code != ExitPanic || asked != 1 {
		t.Fatalf("the killed start: exit %d, the scrubber asked for %d times", code, asked)
	}
	if out := b.out.String(); out != "" {
		t.Fatalf("the killed start wrote lines: %s", out)
	}
	b.errOut.reset()
	if code := b.runOnce(); code != ExitOK {
		t.Fatalf("the third run: exit %d", code)
	}
	want := []map[string]any{{"reason": "unknown", "starts": float64(3), "unclean": float64(1)}}
	if got := b.startReasons(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the start after a start killed in its slow step: %v, want %v", got, want)
	}
}

// A scrubber that cannot be built ends the start with a line on stderr and exit code 1; the
// start is counted all the same, so the next one does not say clean either.
func TestScrubberNotBuilt(t *testing.T) {
	b := newBed(t)
	b.runOnce()
	b.out.reset()
	d := b.deps()
	d.Scrubber = nil
	d.buildScrubber = func() (*redact.Scrubber, error) { return nil, errors.New("no memory") }
	if code := b.wait(b.launch(d)); code != ExitFailure || b.errOut.String() != "nmbd: internal_error: scrubber not built\n" {
		t.Fatalf("exit %d, stderr %q", code, b.errOut.String())
	}
	b.errOut.reset()
	b.runOnce()
	if got := b.startReasons(); len(got) != 1 || got[0]["reason"] != "unknown" || got[0]["unclean"] != float64(1) {
		t.Fatalf("the start after it: %v", got)
	}
}

// killOps panics at the n-th system call of a start on the run folder's descriptors, which is
// what a kill at that point leaves in the folder (nothing more is written; the deferred
// closes change no file). Calls on the folder thread (the socket's) are not counted: a panic
// there could not be caught by the test.
type killOps struct {
	statefile.Ops
	calls  atomic.Int64
	killAt int64
	// renamed is the number of the call that first renamed a file into place (0: none yet).
	renamed atomic.Int64
}

func (k *killOps) step(renames bool) {
	n := k.calls.Add(1)
	if renames {
		k.renamed.CompareAndSwap(0, n)
	}
	if n == k.killAt {
		panic("killed here")
	}
}

func (k *killOps) Open(path string, flags int) (int, error) {
	k.step(false)
	return k.Ops.Open(path, flags)
}
func (k *killOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	k.step(false)
	return k.Ops.Openat(dirfd, name, flags, mode)
}
func (k *killOps) Fstat(fd int, st *syscall.Stat_t) error { k.step(false); return k.Ops.Fstat(fd, st) }
func (k *killOps) Read(fd int, p []byte) (int, error)     { k.step(false); return k.Ops.Read(fd, p) }
func (k *killOps) Write(fd int, p []byte) (int, error)    { k.step(false); return k.Ops.Write(fd, p) }
func (k *killOps) Fchmod(fd int, mode uint32) error       { k.step(false); return k.Ops.Fchmod(fd, mode) }
func (k *killOps) Fchown(fd int, uid, gid int) error {
	k.step(false)
	return k.Ops.Fchown(fd, uid, gid)
}

// Fsync is counted and not passed on: this is a test of many starts, and the disk under the
// test's folder is not its subject.
func (k *killOps) Fsync(int) error { k.step(false); return nil }

func (k *killOps) Renameat(dirfd int, from, to string) error {
	k.step(true)
	return k.Ops.Renameat(dirfd, from, to)
}
func (k *killOps) Unlinkat(dirfd int, name string) error {
	k.step(false)
	return k.Ops.Unlinkat(dirfd, name)
}
func (k *killOps) Flock(fd int, how int) error { k.step(false); return k.Ops.Flock(fd, how) }
func (k *killOps) ReadDirent(fd int, buf []byte) (int, error) {
	k.step(false)
	return k.Ops.ReadDirent(fd, buf)
}
func (k *killOps) SeekStart(fd int) error { k.step(false); return k.Ops.SeekStart(fd) }
func (k *killOps) Random(p []byte) error  { k.step(false); return k.Ops.Random(p) }

// markerState is what the two markers hold, as text.
func (b *bed) markerState() string {
	b.t.Helper()
	return string(readFile(b.t, filepath.Join(b.dir, runName))) + string(readFile(b.t, filepath.Join(b.dir, startsName)))
}

// killed is what a start that was killed at one call left behind, and what the start after it
// said.
type killed struct {
	ended   bool // the call number is past the last call of a whole run
	changed bool // a marker differs from before
	renamed bool // the killed start had made its first rename
	counted bool // the start after it counts one more unclean run
	next    map[string]any
}

// uncleanSoFar is the count of unclean runs in starts.json.
func (b *bed) uncleanSoFar() float64 {
	b.t.Helper()
	n, _ := b.readMarker(startsName)["unclean"].(float64)
	return n
}

// killedAt is, on a bed whose last run stopped cleanly: a start killed at its n-th call on the
// folder, then a start that runs and stops cleanly again. Every run has its own second on the
// wall clock, as every start has its own pid and time on a machine.
func (b *bed) killedAt(n int64) killed {
	b.t.Helper()
	before, unclean := b.markerState(), b.uncleanSoFar()
	ops := &killOps{Ops: statefile.SystemOps(), killAt: n}
	b.ops = ops
	b.clk.Advance(time.Second)
	code := b.quickRun(b.deps())
	b.ops = &killOps{Ops: statefile.SystemOps()} // kills nowhere; no real fsync either
	if code == ExitOK {
		return killed{ended: true}
	}
	if code != ExitPanic {
		b.t.Fatalf("kill at %d: exit %d", n, code)
	}
	k := killed{changed: b.markerState() != before, renamed: ops.renamed.Load() != 0 && ops.renamed.Load() < n}
	b.out.reset()
	b.errOut.reset()
	b.clk.Advance(time.Second)
	if code := b.quickRun(b.deps()); code != ExitOK {
		b.t.Fatalf("kill at %d: the start after it: exit %d (stderr %q)", n, code, b.errOut.String())
	}
	got := b.startReasons()
	if len(got) != 1 {
		b.t.Fatalf("kill at %d: %d component_start lines", n, len(got))
	}
	k.next, k.counted = got[0], b.uncleanSoFar() == unclean+1
	return k
}

// B-R11, finding 7: a start killed at every point. After a run that stopped cleanly, a start is
// killed at its n-th system call on the run folder, for every n up to the end of a whole run,
// and another start follows. That start may say "clean" only when the killed one changed
// neither marker (it is then not to be told from a start that never happened: nothing on this
// machine remembers it). That is so only up to the first rename of a start, which puts its
// count in place: from the call after it on, the next start says unknown and counts an unclean
// run. And what comes before that rename is short: the folder opened, checked and locked, the
// two old markers read, one file of a few bytes written. No sweep, no scrubber, nothing that
// takes time or memory.
func TestStartKilledAtEveryPoint(t *testing.T) {
	// The longest way to the first rename: open root, fstat, openat folder, fstat, close root,
	// flock; two markers read with openat, fstat, read, read, close each; then one atomic
	// write: random name, openat, write, fchown, fchmod, fsync, close, renameat.
	const window = 32
	b := newBed(t)
	b.hung = tier.RealDeadline(t, manyRunsLimit).Done()
	b.ops = &killOps{Ops: statefile.SystemOps()}
	if code := b.quickRun(b.deps()); code != ExitOK {
		t.Fatalf("the first run: exit %d", code)
	}
	clean, traced, last := 0, 0, int64(0)
	for n := int64(1); n <= 200; n++ {
		k := b.killedAt(n)
		if k.ended {
			break
		}
		saysClean := k.next["reason"] == "clean"
		switch {
		case saysClean && (k.changed || k.renamed || k.counted):
			t.Errorf("kill at call %d (after the first rename: %v, markers changed: %v): the next start says clean: %v", n, k.renamed, k.changed, k.next)
		case saysClean:
			clean++
			last = n
		case !k.counted:
			t.Errorf("kill at call %d: the next start says unknown and counts no unclean run: %v", n, k.next)
		default:
			traced++
		}
	}
	if clean == 0 || traced == 0 || last > window {
		t.Fatalf("%d kill points without a trace (the last at call %d), %d with one: the test proves nothing, or the window grew", clean, last, traced)
	}
	t.Logf("a kill at one of the first %d calls of a start leaves no trace; at any of the %d later ones it is counted", last, traced)
}
