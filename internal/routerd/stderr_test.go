package routerd

import (
	"io"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// The tests of the second check of RT-1043b1, finding 2 (B-R05, B-R07): no write to stderr is
// waited for without a bound. stderr is a real pipe nobody reads, filled to the brim, as
// procd's is while procd stands still; the daemon runs on the machine's own monotonic clock,
// and the time until Run returns is measured against the bound of the brief as a number
// (2 s). Before the fix Run had not returned 3 s after the flush bound in any of these.

// endBound is what an end with both pipes stalled may take at most by design: the wait for
// the last log line and the wait for the stderr line, as numbers.
const endBound = 500*time.Millisecond + 500*time.Millisecond

// timedEnd runs fn, which must return code, and returns how long it took on the real
// monotonic clock; over the brief's stop bound, or a wrong code, fails the test.
func timedEnd(t *testing.T, what string, code int, fn func() int) time.Duration {
	t.Helper()
	real := clock.New(nil, nil)
	done := make(chan int, 1)
	from := real.Mono()
	go func() { done <- fn() }()
	select {
	case got := <-done:
		took := real.Mono().Sub(from)
		if got != code {
			t.Fatalf("%s: exit %d, want %d", what, got, code)
		}
		if took >= stopBoundOfBrief {
			t.Fatalf("%s: returned after %v; the bound is %v", what, took, stopBoundOfBrief)
		}
		t.Logf("%s: exit %d after %v", what, got, took.Round(time.Millisecond))
		return took
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatalf("%s: did not return at all", what)
		return 0
	}
}

// realDeps are the bed's dependencies on the machine's clock with the given pipes.
func (b *bed) realDeps(stdout, stderr io.Writer) Deps {
	d := b.deps()
	d.Clock, d.Stdout, d.Stderr = clock.New(nil, nil), stdout, stderr
	return d
}

// A refused start (the run folder is not there) with stderr stalled: exit code 1 after the
// stderr bound, not never.
func TestRefusedStartWithStalledStderr(t *testing.T) {
	b := newBed(t)
	d := b.realDeps(b.out, stalledPipe(t))
	d.Folder.Root = filepath.Join(b.root, "missing")
	took := timedEnd(t, "run folder refused", ExitFailure, func() int { return runBody(d) })
	if took < stderrBound/2 {
		t.Errorf("returned after %v: the line was not waited for at all (stderr was not stalled?)", took)
	}
	// The same for the line of a refused proof and of RefuseStart itself.
	d = b.realDeps(b.out, stalledPipe(t))
	timedEnd(t, "zero proof", ExitFailure, func() int { return Run(sandbox.Proof{}, d) })
	d.Clock = nil
	timedEnd(t, "zero proof, no clock", ExitFailure, func() int { return Run(sandbox.Proof{}, d) })
}

// A panic in the loop with stdout AND stderr stalled: the panic line is waited for for the
// flush bound, then the fixed stderr line for the stderr bound, then Run returns 70. The
// reproduction of the finding.
func TestPanicWithBothPipesStalled(t *testing.T) {
	b := newBed(t)
	d := b.realDeps(stalledPipe(t), stalledPipe(t))
	at := &panicStamp{Clock: d.Clock, value: "ticker broke, token=" + tokenShape()}
	d.Clock = at
	var fromPanic time.Duration
	timedEnd(t, "panic, both stalled (with the start before it)", ExitPanic, func() int {
		code := runBody(d)
		fromPanic = at.Clock.Mono().Sub(at.when)
		return code
	})
	// From the panic itself to the return: the two bounds, and well inside the stop bound.
	if fromPanic < endBound-endBound/10 || fromPanic >= stopBoundOfBrief {
		t.Errorf("from the panic to the return: %v; by design the two bounds, %v", fromPanic, endBound)
	}
	t.Logf("from the panic to the return: %v", fromPanic.Round(time.Millisecond))
}

// panicStamp panics when the loop asks for its ticker and notes when.
type panicStamp struct {
	clock.Clock
	value any
	when  clock.Mono
}

func (p *panicStamp) NewTicker(time.Duration) clock.Ticker {
	p.when = p.Clock.Mono()
	panic(p.value)
}

// The other writes to stderr of the finding, each with stderr stalled: a panic before there is
// a logger, a panic inside the logger, and the writer goroutine gone (the loop's own case).
func TestEveryStderrLineIsBounded(t *testing.T) {
	cases := []struct {
		name  string
		setup func(d *Deps)
	}{
		{"panic opening the run folder", func(d *Deps) { d.Folder.Ops = panicOps{newRecOps()} }},
		{"panic inside the logger", func(d *Deps) { d.Clock = wallPanicClock{d.Clock} }},
		{"writer goroutine gone", func(d *Deps) { d.Stdout = panicWriter{} }},
	}
	for _, c := range cases {
		b := newBed(t)
		d := b.realDeps(b.out, stalledPipe(t))
		c.setup(&d)
		timedEnd(t, c.name, ExitPanic, func() int { return runBody(d) })
	}
}

// A stop signal with both pipes stalled still ends the daemon within the bound with exit
// code 0 and the clean marker (the stop path writes nothing to stderr; this holds it).
func TestStopWithBothPipesStalled(t *testing.T) {
	b := newBed(t)
	d := b.realDeps(stalledPipe(t), stalledPipe(t))
	done := b.launch(d)
	real := clock.New(nil, nil)
	for !exists(filepath.Join(b.dir, runName)) || !exists(filepath.Join(b.dir, startsName)) {
		pauseReal(real, 2*time.Millisecond)
	}
	b.stopc <- syscall.SIGTERM
	timedEnd(t, "stop, both stalled", ExitOK, func() int { return b.wait(done) })
	if run := b.readMarker(runName); run["stop"] != "clean" {
		t.Fatalf("run.json after the stop: %v", run)
	}
}

func pauseReal(c clock.Clock, d time.Duration) {
	timer := c.NewTimer(d)
	defer timer.Stop()
	<-timer.C()
}

// say on the fake clock: with a stderr that takes nothing it returns false when stderrBound
// has passed and not before; the bound is far below the stop bound.
func TestSayWaitsForItsBoundOnly(t *testing.T) {
	if stderrBound != 500*time.Millisecond || flushBound+stderrBound > stopBoundOfBrief/2 {
		t.Fatalf("stderrBound %v, flushBound %v: an end must stay far below the stop bound", stderrBound, flushBound)
	}
	c := tclock.New(testStart(), nil)
	g := newGate()
	defer close(g.open)
	returned := make(chan bool, 1)
	go func() { returned <- say(c, g, []byte("nmbd: panic\n")) }()
	if err := c.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	c.Advance(stderrBound - time.Millisecond)
	select {
	case <-returned:
		t.Fatal("say returned before its bound although the line was not written")
	default:
	}
	c.Advance(time.Millisecond)
	select {
	case ok := <-returned:
		if ok {
			t.Fatal("say reports a line written that was not")
		}
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatal("say did not return when its bound had passed")
	}
	if c.Pending() != 0 {
		t.Errorf("%d timers left by say", c.Pending())
	}
}

// timerPanicClock is a clock whose timers panic.
type timerPanicClock struct{ clock.Clock }

func (timerPanicClock) NewTimer(time.Duration) clock.Timer { panic("no timers") }

// shortWriter takes one byte less than it is given.
type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

// say reports what happened to the line: written; not written by a writer that panics or
// takes less; nothing without a stderr. A clock that is missing or whose timer panics does
// not take the bound away (the machine's clock stands in), and the line is still written.
func TestSayOutcomes(t *testing.T) {
	c := tclock.New(testStart(), nil)
	line := []byte("nmbd: panic\n")
	for name, clk := range map[string]clock.Clock{"fake clock": c, "no clock": nil, "clock whose timer panics": timerPanicClock{c}} {
		out := &syncBuf{}
		if !say(clk, out, line) || out.String() != string(line) {
			t.Errorf("%s: the line was not written: %q", name, out.String())
		}
	}
	if say(c, panicWriter{}, line) || say(c, shortWriter{}, line) || say(c, nil, line) {
		t.Error("say reports a line written that was not")
	}
	if c.Pending() != 0 {
		t.Errorf("%d timers left by say", c.Pending())
	}
}
