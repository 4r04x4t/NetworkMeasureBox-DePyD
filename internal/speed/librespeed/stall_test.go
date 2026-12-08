package librespeed

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

// windowOf runs the download window on a fake clock: early bytes arrive in the grace, late
// bytes in the counted part (the router's row 100 shape: one stream, a slow reader).
func windowOf(t *testing.T, early, late uint64) *dirResult {
	t.Helper()
	clk := clock.New(time.Date(2026, 12, 8, 8, 11, 0, 0, time.UTC), nil)
	r := &run{req: &speed.Request{Clock: clk}}
	res := &dirResult{down: true, streams: 1}
	var total atomic.Uint64
	done := make(chan struct{})
	go func() { r.window(context.Background(), res, &total, graceDown, defaultWindow); close(done) }()
	if err := clk.BlockUntilPending(1, 0); err != nil {
		t.Fatal(err)
	}
	total.Add(early)
	clk.Advance(graceDown)
	if err := clk.BlockUntilPending(1, 0); err != nil {
		t.Fatal(err)
	}
	total.Add(late)
	clk.Advance(defaultWindow - graceDown)
	<-done
	r.judge(context.Background(), res, nil)
	return res
}

// RTDONE: the router's stored 0.18 Mbit/s (7,163,656 B received, 189,363 B counted in
// 8,500 ms) is a stall of the box and keeps no rate.
func TestStallAfterGraceIsNotARate(t *testing.T) {
	res := windowOf(t, 7163656-189363, 189363)
	if res.counted != 189363 || res.length != 8500*time.Millisecond {
		t.Fatalf("window %d B %v", res.counted, res.length)
	}
	if res.rate != nil || res.reason != ReasonDeviceStalled {
		t.Fatalf("rate %v reason %q, want none and %q", res.rate, res.reason, ReasonDeviceStalled)
	}
}

// A steady line, a slow start (TCP slow start, the reason of the grace) and a line that halves
// after a boost keep their rate.
func TestSteadyAndSlowStartKeepTheRate(t *testing.T) {
	for _, c := range []struct{ early, late uint64 }{
		{9 << 20, 51 << 20}, // 48 Mbit/s throughout
		{100 << 10, 51 << 20},
		{9 << 20, 25 << 20},
		{900 << 10, 1 << 10}, // under stallEarly: too little to judge
	} {
		res := windowOf(t, c.early, c.late)
		if res.rate == nil || res.reason != "" {
			t.Fatalf("early %d late %d: rate %v reason %q", c.early, c.late, res.rate, res.reason)
		}
	}
}
