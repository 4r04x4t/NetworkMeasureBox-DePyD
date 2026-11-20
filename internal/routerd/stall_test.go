package routerd

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// The tests of verifier finding 1 (B-R05): the daemon stops within its bound whatever stdout
// does and however many other signals arrive. The first two run the daemon on the machine's
// own monotonic clock with the real signals of the process and a real pipe, and measure the
// stop in real time against the bound of the brief as a number (2 s), not against the limit
// that fails a hung test.

// stopBoundOfBrief is brief 3.1 point 6, as a number.
const stopBoundOfBrief = 2 * time.Second

// stalledPipe is a real pipe nobody reads, filled to the brim: the next write(2) to it blocks
// for good, as a write to procd's pipe does while procd or logd stand still. The descriptor is
// a blocking one, as the daemon's stdout is.
func stalledPipe(t *testing.T) *os.File {
	t.Helper()
	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetNonblock(fds[1], true); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 4096)
	for {
		if _, err := syscall.Write(fds[1], chunk); err != nil {
			if err != syscall.EAGAIN {
				t.Fatal(err)
			}
			break
		}
	}
	for { // the last bytes: a pipe takes a write smaller than a page while a page has room
		if _, err := syscall.Write(fds[1], chunk[:1]); err != nil {
			break
		}
	}
	if err := syscall.SetNonblock(fds[1], false); err != nil {
		t.Fatal(err)
	}
	w := os.NewFile(uintptr(fds[1]), "stalled stdout")
	t.Cleanup(func() {
		// The reader goes away: the writer goroutine of a daemon that is still blocked there
		// gets EPIPE and ends. (SIGPIPE for a descriptor other than 1 and 2 ends no Go program.)
		_ = syscall.Close(fds[0])
		_ = w.Close()
	})
	return w
}

// realRun is one daemon on the real clock with the process's real signals.
type realRun struct {
	t     *testing.T
	b     *bed
	clk   clock.Clock
	done  <-chan int
	limit <-chan struct{}
}

func startReal(t *testing.T, stdout io.Writer) *realRun {
	t.Helper()
	b := newBed(t)
	stop, other, release := Signals()
	t.Cleanup(release)
	r := &realRun{t: t, b: b, clk: clock.New(nil, nil), limit: tier.RealDeadline(t, waitLimit).Done()}
	d := b.deps()
	d.Clock, d.Stop, d.Signals, d.Stdout = r.clk, stop, other, stdout
	r.done = b.launch(d)
	// The daemon is in its loop when both markers are there; the lines are made after them.
	for !exists(filepath.Join(b.dir, runName)) || !exists(filepath.Join(b.dir, startsName)) {
		r.pause(2 * time.Millisecond)
	}
	r.pause(20 * time.Millisecond)
	return r
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// pause waits on the real clock; the whole run is bounded by waitLimit.
func (r *realRun) pause(d time.Duration) {
	r.t.Helper()
	select {
	case <-r.limit:
		r.t.Fatal("the daemon did not get as far as the test needs")
	default:
	}
	timer := r.clk.NewTimer(d)
	defer timer.Stop()
	<-timer.C()
}

func (r *realRun) kill(sig syscall.Signal) {
	r.t.Helper()
	if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
		r.t.Fatal(err)
	}
}

// stopWithin sends the stop signal and fails unless the daemon returned 0 within the brief's
// bound, measured on the real monotonic clock, with the clean marker written.
func (r *realRun) stopWithin(sig syscall.Signal) time.Duration {
	r.t.Helper()
	from := r.clk.Mono()
	r.kill(sig)
	var code int
	select {
	case code = <-r.done:
	case <-r.limit:
		r.t.Fatalf("%v: the daemon did not stop at all", sig)
	}
	took := r.clk.Mono().Sub(from)
	if took >= stopBoundOfBrief {
		r.t.Fatalf("%v: the stop took %v, the bound is %v", sig, took, stopBoundOfBrief)
	}
	if code != ExitOK {
		r.t.Fatalf("%v: exit %d", sig, code)
	}
	if run := r.b.readMarker(runName); run["stop"] != "clean" || run["stopped_ts"] == nil {
		r.t.Fatalf("%v: run.json after the stop: %v", sig, run)
	}
	return took
}

// B-R05, finding 1 (first reproduction: a full stdout pipe, SIGHUP, then SIGTERM: alive after
// 6 s): with stdout stalled from the first line on, a stop signal ends the daemon within the
// bound, exit code 0, the clean marker written. For each of the three stop signals.
func TestStopWithStalledStdout(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT} {
		r := startReal(t, stalledPipe(t))
		r.kill(syscall.SIGHUP)
		r.pause(50 * time.Millisecond)
		took := r.stopWithin(sig)
		if took < flushBound/2 {
			t.Errorf("%v: stopped after %v: the stop line was not waited for at all (stdout was not stalled?)", sig, took)
		}
	}
}

// B-R05, finding 1 (second reproduction: 9 SIGHUP and 9 SIGPIPE, then SIGTERM during a stall:
// SIGTERM dropped): a flood of the other signals, far over the room of their channel, while
// stdout is stalled, and the SIGTERM after it still stops the daemon within the bound.
func TestStopAfterSignalFloodWhileStalled(t *testing.T) {
	r := startReal(t, stalledPipe(t))
	for i := 0; i < 20*otherBuffer; i++ {
		r.kill(syscall.SIGHUP)
		r.kill(syscall.SIGPIPE)
	}
	r.stopWithin(syscall.SIGTERM)
}

// B-R05, finding 4: with stdout working the stop is within the bound in real time too, and
// the stop line is the last line. A wait put into the stop path (3 s of real sleep) fails here
// by its measured time.
func TestStopWithinBoundInRealTime(t *testing.T) {
	out := &syncBuf{}
	r := startReal(t, out)
	r.kill(syscall.SIGHUP)
	r.stopWithin(syscall.SIGTERM)
	lines := decodeLines(t, out.String())
	if len(lines) < 3 || lines[len(lines)-1]["event"] != "component_stop" {
		t.Fatalf("lines of the run: %v", events(lines))
	}
}

// gate is a stdout that takes nothing until it is opened: a stalled pipe for the tests on the
// fake clock.
type gate struct {
	open   chan struct{}
	mu     sync.Mutex
	b      strings.Builder
	writes int
}

func newGate() *gate { return &gate{open: make(chan struct{})} }

func (g *gate) Write(p []byte) (int, error) {
	<-g.open
	g.mu.Lock()
	defer g.mu.Unlock()
	g.writes++
	return g.b.Write(p)
}

func (g *gate) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.b.String()
}

// distinct is a record no repeat counting holds back.
func distinct(i int) record {
	return record{level: levelInfo, event: "signal_ignored", msg: "m", values: []kv{{"n", int64(i)}}}
}

// B-R05, B-R06: while stdout takes nothing, emit never waits: the queue takes its bounded number
// of lines, every further line is dropped and counted, and when stdout takes lines again one
// log_dropped line says how many were lost. No line is lost unsaid.
func TestStalledStdoutDropsAndCounts(t *testing.T) {
	c := tclock.New(testStart(), nil)
	g := newGate()
	l := newLogger(g, c, sharedScrubber(), testPid, nil)
	const emitted = 200
	emits := make(chan struct{})
	go func() {
		defer close(emits)
		for i := 0; i < emitted; i++ {
			l.emit(distinct(i))
			c.Advance(10 * time.Second)
		}
	}()
	select {
	case <-emits:
	case <-tier.RealDeadline(t, waitLimit/2).Done():
		t.Fatal("emit waits for a stdout that takes nothing")
	}
	// The writer holds one line in its blocked write; the queue holds at most queueLines.
	kept := emitted - int(l.dropped)
	if kept < queueLines || kept > queueLines+1 {
		t.Fatalf("%d lines kept while stdout was stalled, want %d or %d (the queue, and one in the write)", kept, queueLines, queueLines+1)
	}
	if len(l.sink.queue) > 32 || cap(l.sink.queue) != 32 {
		t.Fatalf("queue of %d of %d lines; the bound is 32 lines", len(l.sink.queue), cap(l.sink.queue))
	}
	close(g.open)
	settle(l)
	c.Advance(time.Minute)
	l.emit(distinct(emitted))
	settle(l)
	lines := decodeLines(t, g.String())
	if len(lines) != kept+2 {
		t.Fatalf("%d lines after the stall, want the %d kept, the report and the new line", len(lines), kept)
	}
	report := lines[kept]
	if report["event"] != "log_dropped" || report["level"] != "warn" ||
		!reflect.DeepEqual(values(t, report), map[string]any{"lines": float64(emitted - kept)}) {
		t.Fatalf("the report after the stall: %v, want log_dropped with lines %d", report, emitted-kept)
	}
	if got := values(t, lines[kept+1])["n"]; got != float64(emitted) {
		t.Fatalf("the line after the report: %v", lines[kept+1])
	}
	l.close(distinct(-1), flushBound)
}

// B-R05: the last line of a run is waited for for flushBound on the daemon's clock and no
// longer: with stdout stalled, close returns when that time has passed and not before.
func TestCloseWaitsForTheBoundOnly(t *testing.T) {
	if flushBound != 500*time.Millisecond || flushBound >= stopBoundOfBrief/2 {
		t.Fatalf("flushBound %v: the stop path's one wait must stay far below the stop bound", flushBound)
	}
	c := tclock.New(testStart(), nil)
	g := newGate()
	l := newLogger(g, c, sharedScrubber(), testPid, nil)
	l.emit(distinct(0))
	returned := make(chan struct{})
	go func() {
		l.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped"}, flushBound)
		close(returned)
	}()
	if err := c.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	c.Advance(flushBound - time.Millisecond)
	select {
	case <-returned:
		t.Fatal("close returned before its bound although the last line was not written")
	default:
	}
	c.Advance(time.Millisecond)
	select {
	case <-returned:
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatal("close did not return when its bound had passed")
	}
	if c.Pending() != 0 {
		t.Errorf("%d timers left by close", c.Pending())
	}
	close(g.open)
}

// Finding 10: all lines together are capped at 30 a minute whatever their values (a line with
// an ever new value passes the repeat counting each time). The lines over the cap are counted
// and named in one line when there is room for it and for the line that follows it; the stop
// line passes the cap and names what was not reported yet. Second check, finding 4: the
// minute is any span of 60 s, not a fixed window, so the first line after the cap is written
// only when the oldest of the last 30 is more than 60 s ago.
func TestLineRateCap(t *testing.T) {
	const perMinute = 30 // the cap as a number, not as the constant under test
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	for i := 0; i < 500; i++ {
		l.emit(distinct(i))
		c.Advance(100 * time.Millisecond) // 500 lines in 50 s; the first 30 at 0 s to 2.9 s
	}
	if lines := decodeLines(t, out.String()); len(lines) != perMinute {
		t.Fatalf("%d lines written in one minute, want %d", len(lines), perMinute)
	}
	out.Reset()
	c.Advance(10 * time.Second) // 60 s after the first line, to the millisecond
	l.emit(distinct(500))
	c.Advance(time.Millisecond) // the first line is more than 60 s ago: one place, two are needed
	l.emit(distinct(501))
	if text := out.String(); text != "" {
		t.Fatalf("written before two places were free: %s", text)
	}
	c.Advance(100 * time.Millisecond) // the second line is more than 60 s ago too
	l.emit(distinct(502))
	lines := decodeLines(t, out.String())
	if len(lines) != 2 || lines[0]["event"] != "log_dropped" || values(t, lines[0])["lines"] != float64(502-perMinute) ||
		values(t, lines[1])["n"] != float64(502) {
		t.Fatalf("after the minute: %v", lines)
	}
	if lines[0]["seq"] != float64(perMinute+1) || lines[1]["seq"] != float64(perMinute+2) {
		t.Errorf("seq of the report and the line: %v, %v", lines[0]["seq"], lines[1]["seq"])
	}
	for i := 0; i < 100; i++ {
		l.emit(distinct(1000 + i))
	}
	out.Reset()
	l.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped"}, flushBound)
	lines = decodeLines(t, out.String())
	// None of the 100 passed: the report and line 502 took the two places there were.
	if len(lines) != 1 || lines[0]["event"] != "component_stop" || values(t, lines[0])["log_dropped"] != float64(100) {
		t.Fatalf("the stop line after dropped lines: %v", lines)
	}
}
