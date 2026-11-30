package log

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

// tailProc is one process of a component with a tail, on a shared clock and folders.
func tailProc(t *testing.T, clk *fake.FakeClock, f folders, comp Component, keepers int) (*Core, *Logger) {
	t.Helper()
	c, err := NewCore(Options{Clock: clk, PID: 100, Scrubber: &fakeScrubber{}, Synced: func() bool { return true },
		Settings: DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	o := f.options(1, ramFS(48<<20))
	o.TailKeepers = keepers
	l, err := c.Register(comp, o)
	if err != nil {
		t.Fatal(err)
	}
	return c, l
}

func tailFiles(t *testing.T, f folders, comp string) (active, old string) {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(f.persistPath, name)) // #nosec G304 -- the test's own folder
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}
	return read(comp + ".jsonl"), read(comp + ".jsonl.1")
}

// T-C03-17 (T-LOG-7; KF-0258, C03-R04, PF-09; O-F04-326): the tail keeps warn and above and
// component_start, written every 15 minutes only when new lines are buffered, in two generations
// by append within the cap; info lines of update, sandbox and maint (B7, REQ-RM-1336,
// REQ-RM-1356, REQ-RE-0163).
func TestTailContentAndTimer(t *testing.T) {
	f := compFolders(t, "netd")
	clk := fake.New(testStart, nil)
	_, l := tailProc(t, clk, f, CompNetd(), 32) // the cap of 32 keepers: 32 KiB, 16 KiB a generation
	l.Info("normal", "not for the tail")
	l.Warn("degraded", "for the tail")
	l.Info(eventComponentStart, "started", Code("reason", "first_start"))
	if a, _ := tailFiles(t, f, "netd"); a != "" {
		t.Fatal("the tail was written before its timer")
	}
	clk.Advance(TailEvery)
	waitTail(t, l, 1)
	if l.st.tail.ops.Load() != 1 {
		t.Fatal("the first timer round wrote nothing")
	}
	a, _ := tailFiles(t, f, "netd")
	if !strings.Contains(a, `"event":"degraded"`) || !strings.Contains(a, `"event":"component_start"`) || strings.Contains(a, `"event":"normal"`) {
		t.Fatalf("tail after 15 minutes:\n%s", a)
	}
	clk.Advance(TailEvery) // nothing new: nothing written
	waitTail(t, l, 2)
	if ops := l.st.tail.ops.Load(); ops != 1 {
		t.Fatalf("%d writes, want 1: nothing is written without new lines", ops)
	}
	text := strings.Repeat("w", 900)
	for round := range 3 { // 3 × 20 lines of about 1 KiB: the generations change
		for i := range 20 {
			l.Warn("big", text, Int("i", int64(round*100+i)))
		}
		clk.Advance(TailEvery)
		waitTail(t, l, int64(3+round))
	}
	a, old := tailFiles(t, f, "netd")
	if old == "" || int64(len(a)) > 16<<10 || int64(len(old)) > 16<<10 {
		t.Errorf("generations: active %d bytes, .1 %d bytes, each at most 16 KiB", len(a), len(old))
	}
	_, u := tailProc(t, clk, compFolders(t, "update"), CompUpdate(), 1)
	u.Info("update_step", "an update step")
	if !strings.Contains(string(u.st.tail.buf), `"event":"update_step"`) {
		t.Error("an info line of update did not enter its tail (B7)")
	}
}

// waitTail waits for the n-th timer round to end: the timer function counts a round after it
// re-armed its timer, so the next Advance of the test reaches it.
func waitTail(t *testing.T, l *Logger, n int64) {
	t.Helper()
	b := &bed{t: t, ctx: tierCtx(t)}
	b.waitFor("the tail's timer round", func() bool { return l.st.tail.ticks.Load() >= n })
}

// T-C03-92 (review round 2 finding 2), T-C03-17: a loop of 20 clean restarts within an hour
// writes the card 6 times and keeps the rest in tail.pending, which the next start takes in; a
// crash loop flushes at most once per 10 minutes.
func TestTailStopBounds(t *testing.T) {
	f := compFolders(t, "netd")
	clk := fake.New(testStart, nil)
	var ops int64
	for i := range 20 {
		c, l := tailProc(t, clk, f, CompNetd(), 1)
		l.Warn("restart_loop", "a warning before the stop", Int("i", int64(i)))
		c.Close()
		ops += l.st.tail.ops.Load()
		clk.Advance(2 * time.Minute)
	}
	if ops != CleanFlushes {
		t.Fatalf("%d writes to PERSIST in 20 clean restarts within 40 minutes, want %d", ops, CleanFlushes)
	}
	pending, err := os.ReadFile(filepath.Join(f.runPath, pendingFile)) // #nosec G304 -- the test's own folder
	if err != nil || strings.Count(string(pending), `"event":"restart_loop"`) != 14 {
		t.Fatalf("tail.pending holds %d lines (%v), want 14", strings.Count(string(pending), "restart_loop"), err)
	}
	clk.Advance(time.Hour)
	c, _ := tailProc(t, clk, f, CompNetd(), 1)
	c.Close()
	a, _ := tailFiles(t, f, "netd")
	if strings.Count(a, `"event":"restart_loop"`) != 20 {
		t.Fatalf("after an hour the next stop wrote %d of the 20 lines", strings.Count(a, "restart_loop"))
	}
	var crashOps int64
	for i := range 20 { // a crash every minute for 20 minutes
		c, l := tailProc(t, clk, f, CompNetd(), 1)
		l.Crit("crash_loop", "before a crash", nil, Int("i", int64(i)))
		c.CrashFlush()
		crashOps += l.st.tail.ops.Load()
		c.Close()
		clk.Advance(time.Minute)
	}
	if crashOps < 1 || crashOps > 2 {
		t.Fatalf("%d writes in a 20-minute crash loop, want one or two (at most one per 10 minutes)", crashOps)
	}
}
