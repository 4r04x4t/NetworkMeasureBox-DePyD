package memguard

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/speed"
)

// fake is an inner engine that records the plan and runs until its context ends or hold passes.
type fake struct {
	ran     atomic.Bool
	streams int
	hold    time.Duration
}

func (f *fake) Code() string { return "fake" }

func (f *fake) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	f.ran.Store(true)
	f.streams = req.Plan.Streams
	select {
	case <-ctx.Done():
		return speed.Result{Reason: speed.ReasonCancelled}, nil
	case <-time.After(f.hold):
		return speed.Result{}, nil
	}
}

const mib = 1 << 20

func limits() Limits {
	return Limits{Start: 5 * mib, Floor: 3 * mib, PerStream: 2 * mib, Every: time.Millisecond}
}

func fixed(n int64) ReadFunc { return func() (int64, error) { return n, nil } }

func run(t *testing.T, f *fake, read ReadFunc, streams int) speed.Result {
	t.Helper()
	g, err := New(f, limits(), read)
	if err != nil {
		t.Fatal(err)
	}
	res, err := g.Run(context.Background(), speed.Request{Plan: speed.Plan{Streams: streams}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRefusedUnderStart(t *testing.T) {
	f := &fake{}
	res := run(t, f, fixed(5*mib-1), 1)
	if res.Reason != speed.ReasonMemoryLow || f.ran.Load() {
		t.Fatalf("reason %q, ran %v", res.Reason, f.ran.Load())
	}
}

func TestRefusedUnreadable(t *testing.T) {
	f := &fake{}
	res := run(t, f, func() (int64, error) { return 0, errors.New("no proc") }, 1)
	if res.Reason != speed.ReasonMemoryLow || f.ran.Load() {
		t.Fatalf("reason %q, ran %v", res.Reason, f.ran.Load())
	}
}

func TestStreamsScaled(t *testing.T) {
	cases := []struct {
		avail      int64
		asked, got int
	}{
		{6700 << 10, 2, 1}, // the router's idle figure: one stream
		{7 * mib, 2, 2},
		{7 * mib, 4, 2},
		{100 * mib, 4, 4},
		{9 * mib, 0, 3},    // the engine's own default (0) is scaled too (RTFIX3)
		{6700 << 10, 0, 1}, // LibreSpeed's 6 default streams on the idle router: one
	}
	for _, c := range cases {
		f := &fake{}
		if res := run(t, f, fixed(c.avail), c.asked); res.Reason != "" || f.streams != c.got {
			t.Errorf("avail %d asked %d: reason %q streams %d, want %d", c.avail, c.asked, res.Reason, f.streams, c.got)
		}
	}
}

func TestStoppedUnderFloor(t *testing.T) {
	var n atomic.Int64
	read := func() (int64, error) {
		if n.Add(1) == 1 {
			return 8 * mib, nil
		}
		return 3*mib - 1, nil
	}
	f := &fake{hold: time.Minute}
	start := time.Now()
	if res := run(t, f, read, 1); res.Reason != speed.ReasonMemoryLow {
		t.Fatalf("reason %q", res.Reason)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the run was not stopped")
	}
}

func TestOuterCancelKeepsItsReason(t *testing.T) {
	g, _ := New(&fake{hold: time.Minute}, limits(), fixed(8*mib))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, _ := g.Run(ctx, speed.Request{})
	if res.Reason != speed.ReasonCancelled {
		t.Fatalf("reason %q", res.Reason)
	}
}

func TestNewRefusesBadLimits(t *testing.T) {
	for _, l := range []Limits{{}, {Start: 1, Floor: 2, PerStream: 1, Every: 1}, {Start: 2, Floor: 1, Every: 1}} {
		if _, err := New(&fake{}, l, nil); err == nil {
			t.Errorf("%+v accepted", l)
		}
	}
	if _, err := New(nil, RouterLimits(), nil); err == nil {
		t.Error("nil engine accepted")
	}
}

func TestParseAvailable(t *testing.T) {
	good := []byte("MemTotal:  24900 kB\nMemFree: 1900 kB\nMemAvailable:    6700 kB\n")
	if n, err := ParseAvailable(good); err != nil || n != 6700<<10 {
		t.Fatalf("%d %v", n, err)
	}
	for _, b := range []string{"", "MemFree: 1 kB\n", "MemAvailable: x kB\n", "MemAvailable: -1 kB\n", "MemAvailable: 5 MB\n", "MemAvailable: 99999999999999 kB\n"} {
		if _, err := ParseAvailable([]byte(b)); err == nil {
			t.Errorf("%q accepted", b)
		}
	}
}

func TestProcAvailable(t *testing.T) {
	if n, err := ProcAvailable(); err != nil || n <= 0 {
		t.Fatalf("%d %v", n, err)
	}
}

func FuzzParseAvailable(f *testing.F) {
	f.Add([]byte("MemAvailable: 6700 kB\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if n, err := ParseAvailable(b); err == nil && n < 0 {
			t.Fatal(n)
		}
	})
}
