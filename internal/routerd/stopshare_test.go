package routerd

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/engine"
	tclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// Package DIAG-1, G1: the run marker of a stop is written before anything of the stop that can
// take time, and the stop's own work keeps inside stopBudget whatever the probe does.

// cleanOnDisk reports whether run.json says stop clean (false while it does not, or cannot be
// read).
func cleanOnDisk(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, runName)) // #nosec G304 -- the test's folder
	if err != nil {
		return false
	}
	var m map[string]any
	return json.Unmarshal(data, &m) == nil && m["stop"] == "clean"
}

// DIAG1-R1, DIAG1-R2: with every request lost, a stop finds requests in flight and the engine
// would resolve them for engine.Timeout. The clean marker is on disk while the daemon still waits
// for the engine, before the clock moved at all; then the stop ends after at most stopBudget of
// the daemon's clock, with exit 0, and the stop line names the part that was cut (probe).
func TestStopMarkerBeforeTheProbe(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{Lose: true} })
	done := b.startProbe()
	b.inFlight()
	if cleanOnDisk(b.dir) {
		t.Fatal("run.json says clean before the stop")
	}
	b.stopc <- syscall.SIGTERM
	for !cleanOnDisk(b.dir) {
		select {
		case code := <-done:
			t.Fatalf("the daemon ended (exit %d) before the marker was seen clean", code)
		case <-b.deadline():
			t.Fatal("no clean marker while the clock stood still: the marker waits for the probe")
		default:
			runtime.Gosched()
		}
	}
	select {
	case code := <-done:
		t.Fatalf("the stop did not wait for the probe at all (exit %d): the test proves nothing", code)
	default:
	}
	if code := b.stopOnItsTimers(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	checkStopLine(t, b)
}

// inFlight moves the clock 3 s (the bed's advance waits for answers that never come), then to just
// after a fresh send: its request has the whole engine.Timeout left, more than the probe's share
// of the stop. Each step waits until the engine and the loop have armed their timers again.
func (b *probeBed) inFlight() {
	b.t.Helper()
	step := func(d time.Duration) {
		b.clk.Advance(d)
		if err := b.clk.BlockUntilPending(2, waitLimit); err != nil {
			b.t.Fatal(err)
		}
	}
	for i := 0; i < 60; i++ {
		step(50 * time.Millisecond)
	}
	if n := len(b.r.Requests()); n < 4 {
		b.t.Fatalf("%d requests sent: nothing is in flight at the stop", n)
	}
	for sent := len(b.r.Requests()); len(b.r.Requests()) == sent; {
		select {
		case <-b.deadline():
			b.t.Fatal("no fresh request")
		default:
		}
		step(10 * time.Millisecond)
	}
}

// stopOnItsTimers moves the clock only while the stop waits on it (the loop's ticker, the engine's
// timer and the stop's own wait: a step the daemon did not see would eat its share) until the
// daemon returns its exit code.
func (b *probeBed) stopOnItsTimers(done <-chan int) int {
	b.t.Helper()
	for {
		select {
		case code := <-done:
			return code
		case <-b.deadline():
			b.t.Fatal("the daemon did not stop")
		default:
		}
		if b.clk.Pending() >= 3 && settled(b.clk, done) {
			b.clk.Advance(10 * time.Millisecond)
		}
		runtime.Gosched()
	}
}

// settled: the clock's count of timers stayed the same over settleSpins yields of the processor
// and the daemon has not returned meanwhile (done is buffered): the goroutines that had work (the
// log's writer, a closing server) had their turn, and a step of the clock falls on a wait.
func settled(clk interface{ Pending() int }, done <-chan int) bool {
	const settleSpins = 2000
	p := clk.Pending()
	for range settleSpins {
		runtime.Gosched()
		if len(done) > 0 || clk.Pending() != p {
			return false
		}
	}
	return true
}

// checkStopLine: the stop line came at most stopBudget after the clean marker's stopped_ts (both
// on the daemon's clock; the test's own steps may run past the daemon's end), and it names the
// part that was cut (probe).
func checkStopLine(t *testing.T, b *probeBed) {
	t.Helper()
	stop := lineOf(t, b.lines(), "component_stop")
	at, err := time.Parse(time.RFC3339Nano, stop["time"].(string))
	if err != nil {
		t.Fatal(err)
	}
	from := time.UnixMilli(int64(b.readMarker(runName)["stopped_ts"].(float64)))
	if took := at.Sub(from); took > stopBudget || took < engine.Timeout/2 {
		t.Fatalf("the stop line came %v after the marker; want the probe's share, at most %v", took, stopBudget)
	}
	if got := values(t, stop)["stop_cut"]; got != cutProbe {
		t.Fatalf("stop_cut %v, want %q (line %v)", got, cutProbe, stop)
	}
}

// DIAG1-R2: a part of the stop gets its own bound or what is left of the budget, whichever is
// less, never below zero; a part that does not end is left behind after its share, and one that
// ended already is seen even with a share of zero.
func TestStopShares(t *testing.T) {
	clk := tclock.New(testStart(), nil)
	dm := &daemon{clock: clk}
	until := clk.Mono().Add(time.Second)
	if got := dm.left(until, 300*time.Millisecond); got != 300*time.Millisecond {
		t.Fatalf("left %v, want the bound", got)
	}
	if got := dm.left(until, 5*time.Second); got != time.Second {
		t.Fatalf("left %v, want what is left", got)
	}
	clk.Advance(2 * time.Second)
	if got := dm.left(until, time.Second); got != 0 {
		t.Fatalf("left %v after the instant, want 0", got)
	}
	if !dm.bounded(func() {}, 0) {
		// the goroutine may not have run yet: a share of zero sees only what is already over
		t.Log("a quick part was not over at once (allowed)")
	}
	ended := make(chan struct{})
	close(ended)
	if !dm.waitFor(ended, 0) {
		t.Fatal("a part already over was not seen with a share of zero")
	}
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	res := make(chan bool, 1)
	go func() { res <- dm.bounded(func() { <-hang }, 200*time.Millisecond) }()
	if err := clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	clk.Advance(200 * time.Millisecond)
	if <-res {
		t.Fatal("a part that never ends was reported as ended")
	}
}

// probeTick is the bed's tick in steps of 10 ms, each with the engine's sends and replies taken
// (DIAG-1: one jump of TickPeriod let the loop's tick run before the engine had sent anything
// of it, so the probe looked stalled and the test failed now and then on a loaded machine).
func (b *probeBed) probeTick() answer {
	b.t.Helper()
	before, _ := b.record().Record["as_of_mono"].(float64)
	b.advance(TickPeriod, 10*time.Millisecond)
	var a answer
	b.eventually("the record is confirmed after a tick", func() bool {
		a = b.record()
		now, _ := a.Record["as_of_mono"].(float64)
		return a.Known && now > before
	})
	return a
}
