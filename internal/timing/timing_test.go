package timing_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/timing"
)

func newFake() *fake.FakeClock {
	return fake.New(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC), nil)
}

// T-C05-14: wall steps of +1 h, -1 h and back to 1970 change no duration and no firing; Wall()
// follows the step.
func TestWallStepsChangeNoDuration(t *testing.T) {
	to1970 := time.Unix(0, 0).Sub(time.Date(2026, time.November, 11, 12, 0, 3, 0, time.UTC))
	steps := []time.Duration{time.Hour, -time.Hour, to1970}
	for _, step := range steps {
		c := newFake()
		sw := timing.Start(c)
		tm := c.NewTimer(10 * time.Second)
		tk := c.NewTicker(4 * time.Second)
		ctx, cancel := c.WithTimeout(context.Background(), 10*time.Second)
		w0 := c.Wall()
		c.Advance(3 * time.Second)
		c.StepWall(step)
		if got := c.Wall().Sub(w0); got != 3*time.Second+step {
			t.Fatalf("step %v: Wall moved %v", step, got)
		}
		if sw.Elapsed() != 3*time.Second || len(tm.C()) != 0 || len(tk.C()) != 0 || ctx.Err() != nil {
			t.Fatalf("step %v: the step moved a duration or fired something", step)
		}
		c.Advance(7 * time.Second)
		if sw.Ms() != 10000 || len(tm.C()) != 1 || len(tk.C()) != 1 || ctx.Err() == nil {
			t.Fatalf("step %v: elapsed %v, timer %d, ticker %d, ctx %v", step, sw.Elapsed(), len(tm.C()), len(tk.C()), ctx.Err())
		}
		tk.Stop()
		cancel()
	}
}

// T-C05-14: Sleep ends after its monotonic time, whatever the wall clock does.
func TestSleepIgnoresWallStep(t *testing.T) {
	c := newFake()
	done := make(chan error, 1)
	go func() { done <- c.Sleep(context.Background(), 5*time.Second) }()
	if err := c.BlockUntilWaiters(1, 0); err != nil {
		t.Fatal(err)
	}
	c.StepWall(24 * time.Hour)
	if c.Pending() != 1 {
		t.Fatal("a wall step fired the Sleep's timer")
	}
	c.Advance(5 * time.Second)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// T-C05-16: a wall step changes no boot-stamp age.
func TestAgeIgnoresWallStep(t *testing.T) {
	c := newFake()
	b0, _ := c.Boot()
	c.Advance(2 * time.Second)
	c.StepWall(-time.Hour)
	b1, _ := c.Boot()
	if d, ok := clock.Age(b0, b1); !ok || d != 2*time.Second {
		t.Fatalf("age %v %v", d, ok)
	}
}

// A Stopwatch that was never started measures nothing.
func TestZeroStopwatch(t *testing.T) {
	var sw timing.Stopwatch
	if sw.Elapsed() != 0 || sw.Ms() != 0 || !sw.Begin().IsZero() {
		t.Fatal("a zero Stopwatch measured something")
	}
}

// T-C05-13: CloseOnDone closes a blocked net.Pipe read when the context ends; stop after that
// reports false, stop before it keeps the connection open.
func TestCloseOnDone(t *testing.T) {
	c := newFake()
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	ctx, cancel := c.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stop := timing.CloseOnDone(ctx, a)
	errc := make(chan error, 1)
	go func() { _, err := a.Read(make([]byte, 1)); errc <- err }()
	c.Advance(time.Second)
	if err := <-errc; !errors.Is(err, net.ErrClosed) && !strings.Contains(err.Error(), "closed") {
		t.Fatalf("the blocked read ended with %v", err)
	}
	if stop() {
		t.Fatal("stop after the close reported true")
	}
	x, y := net.Pipe()
	defer func() { _ = x.Close(); _ = y.Close() }()
	ctx2, cancel2 := context.WithCancel(context.Background())
	if !timing.CloseOnDone(ctx2, x)() {
		t.Fatal("stop before the end reported false")
	}
	cancel2()
	go func() { _, _ = y.Write([]byte{1}) }()
	if _, err := x.Read(make([]byte, 1)); err != nil {
		t.Fatalf("a stopped CloseOnDone closed the connection: %v", err)
	}
}

// T-C05-17: UTCms truncates to the millisecond and FormatRecord round-trips through ParseRecord.
func TestRecordRoundTrip(t *testing.T) {
	at := time.Date(2026, time.November, 11, 12, 0, 0, 1999999, time.FixedZone("x", 5*3600+45*60))
	ms := timing.UTCms(at)
	if ms%1000 != 1 {
		t.Fatalf("UTCms %d did not truncate", ms)
	}
	back, err := timing.ParseRecord(timing.FormatRecord(ms))
	if err != nil || back != ms || !strings.HasSuffix(timing.FormatRecord(ms), "Z") {
		t.Fatalf("round trip %d %v", back, err)
	}
}

// T-C05-05 style: ParseRecord never panics; an accepted text formats back to a parseable record.
func FuzzParseRecord(f *testing.F) {
	f.Add("2026-11-11T12:00:00.000Z")
	f.Add("2026-11-11T12:00:00+05:45")
	f.Add("2026-11-11T12:00:00")
	f.Add("2026-11-11T12:00:00.123Z")
	f.Fuzz(func(t *testing.T, s string) {
		ms, err := timing.ParseRecord(s)
		if err != nil {
			return
		}
		if back, err := timing.ParseRecord(timing.FormatRecord(ms)); err != nil || back != ms {
			t.Fatalf("%q -> %d -> %d %v", s, ms, back, err)
		}
	})
}
