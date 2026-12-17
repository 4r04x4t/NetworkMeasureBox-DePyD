//go:build !router

package cloudflare

import (
	"context"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
)

// Stall (brief 4.2 stall_timeout, 15 s since the owner's decision of 2026-12-05): a stream
// that gets no byte for longer than the phase is not cut inside it, but its silent time counts
// as uncovered; the other streams still carry the window (owner, 2026-12-05: Python's shape).
func TestStallTimeout(t *testing.T) {
	if stallTimeout != 15*time.Second || headTimeout != 15*time.Second {
		t.Fatalf("timeouts %v %v, want 15 s (owner, 2026-12-05)", stallTimeout, headTimeout)
	}
	b := newBed(t)
	b.step = 50_000_000 // 50 ms
	b.edge.stall = func(conn, req int) bool { return conn == 2+idleSamples && req == 0 }
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	if res.DownBps == nil || res.Reason != "" { // the other three streams carry the window (Python's shape)
		t.Fatalf("reason %q %s", res.Reason, res.RawJSON)
	}
}

// Without the watch a stalled stream would count as covering its window: a stall that
// starts at once and lasts the whole phase must not give a measured download with 4 streams
// of which one moved nothing.
func TestStallNotCovered(t *testing.T) {
	b := newBed(t)
	b.edge.stall = func(conn, req int) bool { return conn >= 2+idleSamples }
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	if res := b.run(req); res.DownBps != nil {
		t.Fatalf("stalled streams measured: %s", res.RawJSON)
	}
}

// Brief 4.5: when the remaining budget is below the upload's estimate after a measured
// download, the upload is not started: partial, cause data_budget_reached.
func TestUploadSkippedByBudget(t *testing.T) {
	rate := uint64(100_000_000) // 100 Mbit/s download: upload estimate 105 MB + 1 MiB
	down := &dirResult{down: true, rate: &rate}
	for _, c := range []struct {
		max  uint64
		fits bool
	}{{50_000_000, false}, {500_000_000, true}} {
		r := newRun(&Engine{}, &speed.Request{Budget: speed.Budget{Decided: true, MaxBytes: c.max}}, func() {})
		r.finDown.Store(10_000_000)
		if r.uploadFits(down) != c.fits {
			t.Fatalf("budget %d: fits %v", c.max, !c.fits)
		}
	}
	r := newRun(&Engine{}, &speed.Request{Budget: speed.Budget{Decided: true, MaxBytes: 1}}, func() {})
	r.budget.Store(false)
	up := &dirResult{reason: speed.ReasonDataBudget}
	if got := r.overall(t.Context(), down, up); got != speed.ReasonPartial || r.rec.FailedDirection.Cause != string(speed.ReasonDataBudget) {
		t.Fatalf("overall %q %+v", got, r.rec.FailedDirection)
	}
}

func TestEstimateBytes(t *testing.T) {
	// 1000/300 Mbit/s: (1.3e9 x 8 x 1.05 / 8) + 4 x 3 x 6 MiB + 1 MiB
	got := EstimateBytes(1_000_000_000, 300_000_000, 6<<20)
	want := uint64(1_365_000_000) + 12*(6<<20) + 1<<20
	if got != want {
		t.Fatalf("estimate %d want %d", got, want)
	}
	if EstimateBytes(^uint64(0), 1, 1) != ^uint64(0) {
		t.Fatal("no saturation")
	}
}

// LOGFIX (live on the Pi, 2026-12-05): the edge never answers the 3rd and 4th concurrent
// download connection. The two live streams carry the window: ok, with their speed.
func TestTwoOfFourSilent(t *testing.T) {
	b := newBed(t)
	b.edge.silent = func(conn, _ int) bool { return conn >= 2+idleSamples+2 && conn < 2+idleSamples+4 }
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	if res.DownBps == nil || res.Reason != "" {
		t.Fatalf("reason %q %s", res.Reason, res.RawJSON)
	}
}

// LOGFIX (the Pi's partial row of 2026-12-05): one stream never started, two lost 1.9 s and
// 1.2 s between requests, one lost the whole window; together they carried more than a window:
// a measured download. All four nearly lost: stream_loss.
func TestCoverageSummedOverStreams(t *testing.T) {
	base := clock.New(nil, nil).Mono()
	to := base.Add(6 * time.Second)
	mk := func(gapNs ...time.Duration) *stream {
		st := &stream{from: base, to: to}
		at := base
		for _, g := range gapNs {
			st.gaps = append(st.gaps, gap{start: at, end: at.Add(g)})
			at = at.Add(g + time.Second)
		}
		return st
	}
	judge := func(streams ...*stream) speed.Reason {
		res := &dirResult{down: true, streams: streams, windowNs: uint64(6 * time.Second), bytes: 506_361_288}
		(&run{req: &speed.Request{}}).judge(context.Background(), res)
		return res.reason
	}
	if r := judge(mk(6*time.Second), mk(1923*time.Millisecond), mk(1163*time.Millisecond), mk(6*time.Second)); r != "" {
		t.Fatalf("the Pi's live shape: %q", r)
	}
	if r := judge(mk(6*time.Second), mk(5*time.Second), mk(5*time.Second), mk(6*time.Second)); r != ReasonStreamLoss {
		t.Fatalf("two seconds of four streams: %q", r)
	}
}

func TestOvershootBounded(t *testing.T) {
	for _, tc := range []struct {
		rmem uint64
		want uint64
	}{
		{64 << 20, 4 * (6 << 20)},
		{0, 4 * (6 << 20)},
		{2 << 20, 4 * (2 << 20)},
	} {
		if got := Overshoot(tc.rmem); got != tc.want {
			t.Errorf("Overshoot(%d) = %d, want %d", tc.rmem, got, tc.want)
		}
	}
}
