package routerd

import (
	"math/rand"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tclock "nmb/internal/testbed/clock"
)

// The tests of the second check of RT-1043b1, findings 4 and 5 (B-R06): the line-rate cap
// holds for every span of 60 s, and a repeat is folded before room is asked for.

const (
	capLines = 30               // the cap as a number
	capSpan  = 60 * time.Second // its span as a number
)

// writtenAt gives the emit time (as an offset on the fake clock) of every line in the output,
// in order. times maps the n of a distinct line to the offset it was emitted at; a log_dropped
// line is written together with the line after it and has that line's time.
func writtenAt(t *testing.T, text string, times map[int]time.Duration) []time.Duration {
	t.Helper()
	var out []time.Duration
	pending := 0
	for _, ln := range decodeLines(t, text) {
		if ln["event"] == "log_dropped" {
			pending++
			continue
		}
		at, ok := times[int(values(t, ln)["n"].(float64))]
		if !ok {
			t.Fatalf("a line that was never emitted: %v", ln)
		}
		for ; pending >= 0; pending-- {
			out = append(out, at)
		}
		pending = 0
	}
	if pending != 0 {
		t.Fatalf("a log_dropped line without a line after it")
	}
	return out
}

// mostInAnySpan is the largest number of the times that lie in one closed span of capSpan.
func mostInAnySpan(at []time.Duration) int {
	most := 0
	for i := range at {
		n := 0
		for j := i; j < len(at) && at[j]-at[i] <= capSpan; j++ {
			n++
		}
		most = max(most, n)
	}
	return most
}

// Finding 4, the reproduction: a line, 29 more just before the first minute ends and 100 right
// after it. A fixed window let 59 lines through within 0.6 s; no span of 60 s may hold more
// than 30.
func TestRateCapAtTheWindowEdge(t *testing.T) {
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	times := map[int]time.Duration{}
	var now time.Duration
	emit := func(from, n int) {
		for i := from; i < from+n; i++ {
			times[i] = now
			l.emit(distinct(i))
		}
	}
	advance := func(d time.Duration) { c.Advance(d); now += d }
	emit(0, 1)
	advance(59500 * time.Millisecond)
	emit(1, 29)
	settle(l)
	advance(600 * time.Millisecond)
	emit(100, 100)
	at := writtenAt(t, out.String(), times)
	if len(at) != capLines+1 || mostInAnySpan(at) != capLines {
		t.Fatalf("%d lines written, at most %d in one span of %v; want %d and %d (the first line is out of the span by then, one place is free)",
			len(at), mostInAnySpan(at), capSpan, capLines+1, capLines)
	}
	// Until the 29 lines of 59.5 s are more than a minute old nothing more is written.
	advance(59400*time.Millisecond - time.Millisecond)
	emit(1000, 50)
	if got := len(writtenAt(t, out.String(), times)); got != capLines+1 {
		t.Fatalf("%d lines written before the span had passed, want %d", got, capLines+1)
	}
}

// Finding 4: with a clock that does not advance the cap is reached and stays reached: 30
// lines, however many are emitted, and no timer or goroutine is needed to find that out.
func TestRateCapWithAStandingClock(t *testing.T) {
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	for round := 0; round < 3; round++ {
		for i := 0; i < 1000; i++ {
			l.emit(distinct(round*1000 + i))
		}
		if got := len(decodeLines(t, out.String())); got != capLines {
			t.Fatalf("round %d: %d lines written with a standing clock, want %d", round, got, capLines)
		}
	}
	if c.Pending() != 0 {
		t.Fatalf("%d timers: the cap must not need one", c.Pending())
	}
	out.Reset()
	l.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped"}, flushBound)
	if lines := decodeLines(t, out.String()); len(lines) != 1 || values(t, lines[0])["log_dropped"] != float64(3000-capLines) {
		t.Fatalf("the stop line: %v", lines)
	}
}

// Finding 4, as a property: bursts and pauses of any length, 12 different schedules. No closed
// span of 60 s holds more than 30 written lines (the reports of dropped lines counted), and
// the cap is not stricter than it says: in every schedule some span holds all 30.
func TestNoSpanHoldsMoreThanTheCap(t *testing.T) {
	steps := []time.Duration{0, time.Millisecond, 100 * time.Millisecond, 999 * time.Millisecond, 2 * time.Second, 29 * time.Second,
		59999 * time.Millisecond, 60 * time.Second, 60001 * time.Millisecond, 3 * time.Minute}
	for seed := int64(1); seed <= 12; seed++ {
		rnd := rand.New(rand.NewSource(seed)) // #nosec G404 -- a test schedule, not a secret
		c := tclock.New(testStart(), nil)
		l, out := testLogger(t, c, nil)
		times := map[int]time.Duration{}
		var now time.Duration
		n := 0
		for step := 0; step < 200; step++ {
			for k := rnd.Intn(36); k > 0; k-- {
				times[n] = now
				l.emit(distinct(n))
				n++
			}
			settle(l) // the writer has taken the burst: only the cap decides, not the queue
			d := steps[rnd.Intn(len(steps))]
			c.Advance(d)
			now += d
		}
		at := writtenAt(t, out.String(), times)
		if most := mostInAnySpan(at); most != capLines {
			t.Fatalf("seed %d: %d lines in one span of %v (of %d written, %d emitted); want exactly the cap, %d", seed, most, capSpan, len(at), n, capLines)
		}
	}
}

// sameLine is a line that repeats.
func sameLine() record {
	return record{level: levelInfo, event: "signal_ignored", msg: "signal ignored", values: []kv{{"signal", "hup"}}}
}

// Finding 5, the reproduction: after the cap is reached, 100 lines equal to one already
// written within the repeat window are repeats, not dropped lines: no log_dropped line names
// them, and the next written line of that kind carries repeated 100.
func TestRepeatsAreFoldedBeforeTheCap(t *testing.T) {
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	l.emit(sameLine())
	for i := 0; i < capLines-1; i++ {
		l.emit(distinct(i)) // the cap is reached
	}
	for i := 0; i < 100; i++ {
		l.emit(sameLine())
		c.Advance(100 * time.Millisecond)
	}
	if l.dropped != 0 {
		t.Fatalf("%d of the 100 repeats counted as dropped lines", l.dropped)
	}
	c.Advance(61 * time.Second)
	out.Reset()
	l.emit(sameLine())
	lines := decodeLines(t, out.String())
	if len(lines) != 1 || lines[0]["event"] != "signal_ignored" || values(t, lines[0])["repeated"] != float64(100) {
		t.Fatalf("after the window: %v; want the one line with repeated 100 and no log_dropped", lines)
	}
}

// Finding 5: repeats are folded while stdout takes nothing and the queue is full, too; and a
// new line that finds no room there is dropped each time it comes, not taken for a repeat of
// itself.
func TestRepeatsAreFoldedWhileStdoutIsStalled(t *testing.T) {
	c := tclock.New(testStart(), nil)
	g := newGate()
	l := newLogger(g, c, sharedScrubber(), testPid, nil)
	// Fill the queue and the writer's hands (one line in its blocked write), below the cap.
	emitted := 0
	for emitted-int(l.dropped) < queueLines+1 {
		l.emit(distinct(emitted))
		emitted++
		c.Advance(3 * time.Second)
		runtime.Gosched()
	}
	l.dropped = 0
	// The last line that got in is within its repeat window: its repeats need no room.
	lastIn := distinct(emitted - 1)
	for i := 0; i < 50; i++ {
		l.emit(lastIn)
	}
	if l.dropped != 0 {
		t.Fatalf("%d repeats counted as dropped while the queue was full", l.dropped)
	}
	for i := 0; i < 50; i++ {
		l.emit(distinct(1000))
	}
	if l.dropped != 50 {
		t.Fatalf("a line that was never written was taken for a repeat: dropped %d, want 50", l.dropped)
	}
	close(g.open)
	l.close(sameLine(), flushBound)
}

// The repeat memory is larger than the cap: a line written within the last minute is always
// still known.
func TestRepeatMemoryCoversTheCap(t *testing.T) {
	if maxRepeatKeys <= maxLinesPerMinute || repeatWindow > rateWindow {
		t.Fatalf("repeat memory of %d keys for %v, cap of %d lines in %v", maxRepeatKeys, repeatWindow, maxLinesPerMinute, rateWindow)
	}
}

// Finding 5, the other side: a line that finds no room is not noted as written. Its repeats
// are not folded onto a line nobody saw, the count of the kind is kept, and the next line of
// that kind that is written carries it, after the report of what was dropped.
func TestADroppedLineIsNoRepeatAnchor(t *testing.T) {
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	l.emit(sameLine()) // written at 0 s
	for i := 0; i < 14; i++ {
		l.emit(distinct(i))
	}
	settle(l) // the writer has taken them: below, only the cap decides, not the queue
	c.Advance(30 * time.Second)
	for i := 0; i < 15; i++ {
		l.emit(distinct(100 + i)) // the cap is reached
	}
	settle(l)
	for i := 0; i < 5; i++ {
		l.emit(sameLine()) // within the repeat window: 5 repeats
	}
	c.Advance(31 * time.Second) // 61 s: the 15 lines of 0 s are out of the span
	for i := 0; i < 15; i++ {
		l.emit(distinct(200 + i)) // the cap is reached again
	}
	out.Reset()
	for i := 0; i < 3; i++ {
		l.emit(sameLine()) // its repeat window has passed and there is no room: dropped
	}
	if text := out.String(); text != "" || l.dropped != 3 {
		t.Fatalf("written %q, dropped %d; want nothing and 3", text, l.dropped)
	}
	c.Advance(30*time.Second + time.Millisecond) // the lines of 30 s are out of the span
	l.emit(sameLine())
	lines := decodeLines(t, out.String())
	if len(lines) != 2 || lines[0]["event"] != "log_dropped" || values(t, lines[0])["lines"] != float64(3) ||
		lines[1]["event"] != "signal_ignored" || values(t, lines[1])["repeated"] != float64(5) {
		t.Fatalf("when there was room again: %v; want log_dropped 3, then the line with repeated 5", lines)
	}
}

// valve is a stdout that can be closed and opened again.
type valve struct {
	mu     sync.Mutex
	cond   *sync.Cond
	closed bool
	b      strings.Builder
}

func newValve() *valve {
	v := &valve{}
	v.cond = sync.NewCond(&v.mu)
	return v
}

func (v *valve) set(closed bool) {
	v.mu.Lock()
	v.closed = closed
	v.cond.Broadcast()
	v.mu.Unlock()
}

func (v *valve) Write(p []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for v.closed {
		v.cond.Wait()
	}
	return v.b.Write(p)
}

func (v *valve) String() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.b.String()
}

// Findings 4 and 5 together with the stalls of finding 1 (the second check's own accounting
// test): stdout stalls and recovers at random, the clock moves at random, lines of new values
// are emitted in bursts. Every emitted line is either written, in order, or named in exactly
// one count (a log_dropped line or the stop line): none is lost unsaid, none counted twice.
func TestEveryLineIsWrittenOrCounted(t *testing.T) {
	for seed := int64(1); seed <= 20; seed++ {
		emitted, text := randomStalls(seed)
		written, reported := accounted(t, seed, text)
		if written+reported != emitted {
			t.Fatalf("seed %d: emitted %d, written %d, reported dropped %d", seed, emitted, written, reported)
		}
	}
}

// randomStalls runs a logger through 400 random steps (stdout closed, opened, the clock moved,
// a burst of new lines) and a last line; it returns how many lines were emitted and the output.
func randomStalls(seed int64) (emitted int, text string) {
	rnd := rand.New(rand.NewSource(seed)) // #nosec G404 -- a test schedule, not a secret
	c := tclock.New(testStart(), nil)
	v := newValve()
	l := newLogger(v, c, sharedScrubber(), testPid, nil)
	for step := 0; step < 400; step++ {
		switch rnd.Intn(6) {
		case 0:
			v.set(true)
		case 1:
			v.set(false)
			for rnd.Intn(2) == 0 && len(l.sink.queue) > 0 {
				runtime.Gosched()
			}
		case 2:
			c.Advance(time.Duration(rnd.Intn(40000)) * time.Millisecond)
		default:
			for k := rnd.Intn(50); k > 0; k-- {
				l.emit(distinct(emitted))
				emitted++
			}
		}
	}
	v.set(false)
	l.close(record{level: levelInfo, event: "component_stop", msg: "daemon stopped"}, time.Hour)
	return emitted, v.String()
}

// accounted counts the lines of distinct that were written, in order, and the lines the
// log_dropped lines and the stop line name as dropped.
func accounted(t *testing.T, seed int64, text string) (written, reported int) {
	t.Helper()
	last := -1
	for _, ln := range decodeLines(t, text) {
		switch ln["event"] {
		case "signal_ignored":
			n := int(values(t, ln)["n"].(float64))
			if n <= last {
				t.Fatalf("seed %d: order broken: %d after %d", seed, n, last)
			}
			last = n
			written++
		case "log_dropped":
			reported += int(values(t, ln)["lines"].(float64))
		case "component_stop":
			d, _ := values3(t, ln)["log_dropped"].(float64)
			reported += int(d)
		}
	}
	return written, reported
}

// Finding 4, before the ring of times is full: a daemon that has been up for a while has
// written 29 lines, and lines were dropped meanwhile (stdout stood still). One place is left
// and the report of the dropped lines would need a second one: nothing is written, and the
// span still holds 29. (The places of the ring that hold no line yet must not count as lines
// of long ago; planted: the ring read from its next place instead of its oldest line.)
func TestRateCapBeforeTheRingIsFull(t *testing.T) {
	c := tclock.New(testStart(), nil)
	c.Advance(10 * time.Minute)
	l, out := testLogger(t, c, nil)
	for i := 0; i < capLines-1; i++ {
		l.emit(distinct(i))
	}
	settle(l)
	if got := l.free(c.Mono()); got != 1 {
		t.Fatalf("%d places free after %d lines, want 1", got, capLines-1)
	}
	l.dropped = 3 // as after a stall of stdout
	out.Reset()
	l.emit(distinct(100))
	if text := out.String(); text != "" || l.dropped != 4 {
		t.Fatalf("written %q, dropped %d; want nothing (one place, two needed) and 4", text, l.dropped)
	}
	c.Advance(capSpan + time.Millisecond)
	if got := l.free(c.Mono()); got != capLines {
		t.Fatalf("%d places free when every line is out of the span, want %d", got, capLines)
	}
}
