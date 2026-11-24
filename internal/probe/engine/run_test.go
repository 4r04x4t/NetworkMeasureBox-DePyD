package engine

import (
	"context"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	fakeclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// T-M01-09 (REQ-TS-0041): Run itself, on its own goroutine with the FakeClock's timers: it
// sends at the interval, takes the replies from the channel, finishes the minute, and ends
// when its context ends, closing the socket.
func TestRunLoop(t *testing.T) {
	clk := fakeclock.New(start, time.UTC)
	r := fakeicmp.New(clk, echo.V4, 64, always(15*time.Millisecond))
	var mu sync.Mutex
	var out []minute.Summary
	e, err := New(Config{Targets: []netip.Addr{targetA}, Interval: interval}, Deps{Clock: clk,
		Open:   func(echo.Family) (Conn, error) { return r, nil },
		Random: func(p []byte) error { return nil },
		Emit:   func(s minute.Summary) { mu.Lock(); out = append(out, s); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	const step = 5 * time.Millisecond
	for elapsed := time.Duration(0); elapsed < time.Minute+2*time.Second; elapsed += step {
		if err := clk.BlockUntilPending(1, 0); err != nil {
			t.Fatal(err)
		}
		clk.Advance(step)
		r.Deliver()
		waitIdle(t, e, len(r.Requests()))
	}
	cancel()
	if err := stopRun(t, clk, r, done); err != context.Canceled {
		t.Fatalf("Run returned %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(out) != 1 || out[0].Sent != 120 || out[0].Lost != 0 || out[0].Min != 15000 {
		t.Fatalf("minutes %+v", out)
	}
	if !r.Closed() {
		t.Fatal("the socket was not closed at the end")
	}
}

// stopRun keeps the fake clock and the fake's replies moving after the context ended until Run
// returns (it resolves the requests in flight first), at most 4 s of fake time.
func stopRun(t *testing.T, clk *fakeclock.FakeClock, r *fakeicmp.Responder, done <-chan error) error {
	t.Helper()
	const step = 5 * time.Millisecond
	for el := time.Duration(0); el < 4*time.Second; el += step {
		select {
		case err := <-done:
			return err
		default:
		}
		if clk.BlockUntilPending(1, 100*time.Millisecond) != nil {
			continue // Run may be returning: no timer is left
		}
		clk.Advance(step)
		r.Deliver()
	}
	t.Fatal("Run did not return within its stop bound")
	return nil
}

// waitIdle lets the engine take what was delivered: the reading counts every request sent and
// answered so far (each reply comes 15 ms after its request, so all but the newest are in).
func waitIdle(t *testing.T, e *Engine, sent int) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		s := e.Stats().Snapshot().Targets[0]
		if int(s.Answered+s.LostTimeout) >= sent-1 { // #nosec G115 -- counts of one test run
			return
		}
		runtime.Gosched()
	}
}

// T-M01-03, brief 6.7 (memory on the router; the method of RT-1043b6's callheap_test.go): in
// the steady state the engine allocates nothing per request and reply: over 30 simulated
// minutes of four targets at 500 ms, the bytes the heap profile books to frames of
// nmb/internal/probe are below 64 B per request (the summaries handed out are values, the
// readings' copies are made by the reader, not here), and the heap after a forced GC does not
// grow from minute 10 to minute 40.
func TestSteadyStateMemory(t *testing.T) {
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 1
	t.Cleanup(func() { runtime.MemProfileRate = old })
	targets := []netip.Addr{targetA, targetB, netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2")}
	b := newBed(t, targets, interval, always(12*time.Millisecond))
	b.run(10 * time.Minute)
	b.out = b.out[:0:0]
	at10 := heapAfterGC()
	b0 := probeAlloc()
	sent0 := len(b.r.Sent)
	b.run(30 * time.Minute)
	runtime.GC()
	per := (probeAlloc() - b0) / int64(len(b.r.Sent)-sent0)
	at40 := heapAfterGC()
	t.Logf("engine: %d B per request from nmb/internal/probe frames; heap after GC %d B at minute 10, %d B at 40; state %d B",
		per, at10, at40, b.e.stateBytes())
	if per > 64 {
		t.Errorf("%d B allocated per request in the steady state", per)
	}
	// the bed keeps every request it saw (the fake's record, ~48 B each) and the summaries
	if grow := int64(at40) - int64(at10); grow > int64(len(b.r.Sent)-sent0)*96+int64(len(b.out))*128+64<<10 { // #nosec G115 -- heap profile byte counts of one test run, far below 2^63
		t.Errorf("heap grew by %d B from minute 10 to 40", grow)
	}
	if s := b.e.stateBytes(); s > 16<<10 {
		t.Errorf("per-engine state %d B for 4 targets at 500 ms (brief 6.7: small)", s)
	}
}

func heapAfterGC() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// probeAlloc sums the heap profile's allocations whose stack has a frame of the probe engine,
// leaving out the test bed's own frames (the fake responder records every request).
func probeAlloc() int64 {
	n, _ := runtime.MemProfile(nil, true)
	recs := make([]runtime.MemProfileRecord, n+64)
	n, _ = runtime.MemProfile(recs, true)
	var sum int64
	for _, r := range recs[:n] {
		if probeStack(r.Stack()) {
			sum += r.AllocBytes
		}
	}
	return sum
}

func probeStack(pcs []uintptr) bool {
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		if strings.HasPrefix(f.Function, "nmb/internal/testbed/") || strings.Contains(f.Function, "_test.") ||
			strings.Contains(f.Function, ".(*bed).") || strings.Contains(f.Function, ".newBed") {
			return false
		}
		if strings.HasPrefix(f.Function, "nmb/internal/probe/") {
			return true
		}
		if !more {
			return false
		}
	}
}

// stateBytes is the memory of the engine's own state: the pending table, the targets with their
// two minute buffers, and the scratch buffer.
func (e *Engine) stateBytes() int {
	n := len(e.pend.slots)*int(unsafe.Sizeof(pending{})) + cap(e.scratch)*4 + int(unsafe.Sizeof(*e))
	for i := range e.targets {
		n += int(unsafe.Sizeof(e.targets[i])) + 2*(e.perMinute())*4
	}
	return n
}

func (e *Engine) perMinute() int { return cap(e.scratch) }
