package routerd

import (
	"os"
	"runtime"
	"runtime/metrics"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/tier"
)

// chanTicker is a ticker the test fires by hand: a send returns when the daemon's loop took
// the tick, so the test and the loop stay in step without any clock.
type chanTicker struct{ ch chan time.Time }

func (t chanTicker) C() <-chan time.Time { return t.ch }
func (chanTicker) Stop()                 {}
func (chanTicker) Reset(time.Duration)   {}

// tickClock hands the daemon the test's ticker.
type tickClock struct {
	clock.Clock
	ticker chanTicker
}

func (c tickClock) NewTicker(time.Duration) clock.Ticker { return c.ticker }

// lineCounter is a stdout that keeps nothing.
type lineCounter struct{ n atomic.Int64 }

func (c *lineCounter) Write(p []byte) (int, error) {
	c.n.Add(1)
	return len(p), nil
}

// liveHeap is the bytes of live heap objects after a full collection.
func liveHeap() uint64 {
	runtime.GC()
	runtime.GC()
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// limits reads the three router limits of the Go runtime without changing them.
func limits() [3]uint64 {
	s := []metrics.Sample{{Name: "/sched/gomaxprocs:threads"}, {Name: "/gc/gogc:percent"}, {Name: "/gc/gomemlimit:bytes"}}
	metrics.Read(s)
	return [3]uint64{s[0].Value.Uint64(), s[1].Value.Uint64(), s[2].Value.Uint64()}
}

// tickRun is a daemon whose ticks and signals the test hands over one by one.
type tickRun struct {
	t      *testing.T
	b      *bed
	ticker chanTicker
	// sig has no room: a send returns when the loop took the signal, and the tick sent after
	// it when the signal is handled, so every signal is seen at its own time.
	sig   chan os.Signal
	lines *lineCounter // stdout: not a buffer, what the test keeps must not count as the daemon's heap
	limit <-chan struct{}
	ticks int
	done  <-chan int
}

// ticksPerLine: a repeated signal makes a line once per repeat window of 60 s.
const ticksPerLine = int(repeatWindow / TickPeriod)

func startTickRun(t *testing.T) *tickRun {
	t.Helper()
	r := &tickRun{t: t, b: newBed(t), ticker: chanTicker{ch: make(chan time.Time)}, sig: make(chan os.Signal),
		lines: &lineCounter{}, limit: tier.RealDeadline(t, hangLimit).Done()}
	r.b.clock = tickClock{Clock: r.b.clk, ticker: r.ticker}
	d := r.b.deps()
	d.Stdout, d.Signals = r.lines, r.sig
	r.done = r.b.launch(d)
	r.written(3) // the three start lines
	return r
}

// written waits until stdout has taken want lines. A minute of the daemon's clock passes in
// microseconds in this test, so the writer goroutine of the lines must be given the time it
// has between real ticks.
func (r *tickRun) written(want int64) {
	r.t.Helper()
	for r.lines.n.Load() < want {
		select {
		case <-r.limit:
			r.t.Fatalf("%d lines written, want %d", r.lines.n.Load(), want)
		default:
			runtime.Gosched()
		}
	}
}

// tick is n times: SIGHUP, a tick, 5 s on the clock. After every signal that makes a line the
// test waits until that line is written.
func (r *tickRun) tick(n int) {
	r.t.Helper()
	for i := 0; i < n; i++ {
		r.sig <- os.Signal(syscall.SIGHUP)
		r.ticker.ch <- time.Time{} // the loop is back at its select: the signal is handled
		if r.ticks%ticksPerLine == 0 {
			r.written(int64(3 + r.ticks/ticksPerLine + 1))
		}
		r.ticks++
		r.b.clk.Advance(TickPeriod)
	}
}

// B-R08 (A3-R23, A3-R26): the daemon changes none of the router limits (GOMAXPROCS, GC percent,
// memory limit), and its live heap is flat: after 10,000 ticks, each with a signal that is
// logged or counted, it is within 64 KiB of the heap after 100 ticks, and the growth since the
// start of the daemon is below 2 MiB.
func TestHeapFlatAndLimitsUntouched(t *testing.T) {
	const flat, bound = 64 << 10, 2 << 20
	before, base := limits(), liveHeap()
	r := startTickRun(t)
	r.tick(100)
	early := liveHeap()
	r.tick(9900)
	late := liveHeap()
	if late > early+flat {
		t.Errorf("live heap grew from %d B after 100 ticks to %d B after 10,000 (more than %d)", early, late, flat)
	}
	if late > base+bound {
		t.Errorf("live heap %d B, %d B before the daemon: more than %d above", late, base, bound)
	}
	if code := r.b.stop(r.done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	// Three start lines, the stop line, and the signal line of every twelfth tick.
	if n := r.lines.n.Load(); n != 4+(10000+11)/12 {
		t.Errorf("%d lines written in 10,000 ticks", n)
	}
	if after := limits(); after != before {
		t.Errorf("runtime limits changed by the daemon: %v, before %v", after, before)
	}
}
