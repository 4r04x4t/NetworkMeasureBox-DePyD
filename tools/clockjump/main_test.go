package main

import (
	"bytes"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeClocks drives the check with the test bed's fake clock. steps maps the n-th Sleep to a
// wall step made right after it (the WSL pattern: +1 h, and back 0.1 s later).
type fakeClocks struct {
	c      *clock.FakeClock
	m0     time.Duration
	sleeps int
	steps  map[int]time.Duration
}

func newFake(steps map[int]time.Duration) *fakeClocks {
	c := clock.New(time.Date(2026, time.November, 10, 14, 0, 0, 0, time.UTC), nil)
	m0, _ := c.Monotonic()
	return &fakeClocks{c: c, m0: m0, steps: steps}
}

func (f *fakeClocks) Wall() time.Time { return f.c.Wall() }
func (f *fakeClocks) Mono() time.Duration {
	m, _ := f.c.Monotonic()
	return m - f.m0
}
func (f *fakeClocks) Sleep(d time.Duration) {
	f.c.Advance(d)
	f.sleeps++
	if s, ok := f.steps[f.sleeps]; ok {
		f.c.StepWall(s)
	}
}

// REQ-DV-0008: the loop ends at a fixed monotonic end time, also when the wall clock steps.
func TestEndsAfterThirtySeconds(t *testing.T) {
	f := newFake(map[int]time.Duration{100: -time.Hour, 200: 2 * time.Hour})
	var out bytes.Buffer
	run(f, &out)
	if f.Mono() != checkFor || f.sleeps != int(checkFor/every) {
		t.Fatalf("ended after %v of monotonic time and %d samples", f.Mono(), f.sleeps)
	}
}

// The WSL jump of 2026-11-10 (+1 h for 0.1 s every 5 s): every jump out and back is counted.
func TestCountsJump(t *testing.T) {
	steps := map[int]time.Duration{}
	for s := 500; s < 3000; s += 500 {
		steps[s], steps[s+10] = time.Hour, -time.Hour
	}
	var out bytes.Buffer
	code := run(newFake(steps), &out)
	if code != 1 || out.String() != "clock jumps in 30 s: 10\n" {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
	out.Reset()
	if code := run(newFake(nil), &out); code != 0 || out.String() != "clock jumps in 30 s: 0\n" {
		t.Fatalf("a steady clock: exit %d, output %q", code, out.String())
	}
}

// documentedLoop is the check of DEV_SETUP_WINDOWS.md@ad3758c:112-117 transcribed: it sets its
// end reference pm to the latest reading on every pass. limit bounds the transcription so the
// test ends; it reports whether the loop ended by itself.
func documentedLoop(c clocks, limit int) bool {
	p, pm := c.Wall(), c.Mono()
	for i := 0; i < limit; i++ {
		if !(c.Mono() < pm+30*time.Second) {
			return true
		}
		t, m := c.Wall(), c.Mono()
		_ = moved(t, p, m, pm) > threshold
		p, pm = t, m
		c.Sleep(every)
	}
	return false
}

// The fault (brief F-06 10.3): the documented loop does not end within 10 virtual minutes.
func TestDocumentedLoopNeverEnds(t *testing.T) {
	f := newFake(nil)
	if documentedLoop(f, int(10*time.Minute/every)) {
		t.Fatal("the documented loop ended; the fault would be gone")
	}
	if f.Mono() < 10*time.Minute {
		t.Fatalf("only %v of virtual time passed", f.Mono())
	}
}
