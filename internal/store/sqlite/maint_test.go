package sqlite

import (
	"testing"
	"time"

	"nmb/internal/store"
)

func opts64(v ...int64) []store.Opt[int64] {
	out := make([]store.Opt[int64], len(v))
	for i, x := range v {
		if x < 0 {
			out[i] = store.None[int64]()
		} else {
			out[i] = store.Some(x)
		}
	}
	return out
}

// T-ROLL-2: the minute formulas. p95 by nearest rank (95·n + 99)/100 − 1; for n = 20 the index
// is 18 where Python's int(n·0.95) gives 19 (O-F04-031).
func TestSummarize(t *testing.T) {
	m := Summarize(opts64(100, -1, 300, 200))
	if m.Sent != 4 || m.Lost != 1 || m.RTTMin.Or(0) != 100 || m.RTTMax.Or(0) != 300 || m.RTTAvg.Or(0) != 200 ||
		m.JitterUs.Or(0) != 150 || m.RTTP95.Or(0) != 300 {
		t.Fatalf("%+v", m)
	}
	var twenty []int64
	for i := range 20 {
		twenty = append(twenty, int64(i+1)*10)
	}
	if got := Summarize(opts64(twenty...)).RTTP95.Or(0); got != 190 {
		t.Fatalf("p95 of 20 = %d, want 190 (index 18)", got)
	}
	all := Summarize(opts64(-1, -1))
	if all.Lost != 2 || all.RTTMin.Set() || all.JitterUs.Set() || all.RTTP95.Set() {
		t.Fatalf("all lost: %+v (unknown values must be absent)", all)
	}
}

func minutes(t *testing.T, s *Store) []store.Minute {
	t.Helper()
	p, err := s.Minutes(t.Context(), t0.Add(-24*time.Hour), t0.Add(24*time.Hour), store.None[int64](), "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	return p.Rows
}

// T-ROLL-1 and the dirty-minute rule: a minute is computed once settled, and again when a late
// sample of it arrives (Python never counts late samples, KF-0253).
func TestRollupDirtyAndLate(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	addN(t, s, t0, 60, time.Second)
	if n, _ := s.Rollup(t.Context(), t0.Add(time.Minute)); n != 0 {
		t.Fatal("rolled an unsettled minute")
	}
	if n, err := s.Rollup(t.Context(), t0.Add(time.Minute+RollupSettle)); n != 1 || err != nil {
		t.Fatalf("rolled %d %v", n, err)
	}
	if _, _, err := s.AddSamples(t.Context(), []store.Sample{{TargetID: 1, TS: t0.Add(500 * time.Millisecond)}}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.Rollup(t.Context(), t0.Add(5*time.Minute))
	m := minutes(t, s)
	if len(m) != 1 || m[0].Sent != 61 || m[0].Lost != 1 {
		t.Fatalf("minutes %+v", m)
	}
}

// T-ROLL-1 adjusted (O-F04-023): after a backward step the minutes that had samples keep their
// value; samples stored in them afterwards are held back and counted.
func TestRollupFrozenAfterBackwardStep(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	addN(t, s, t0, 120, time.Second) // two minutes
	if err := s.ClockStepped(t.Context(), t0, -time.Hour); err != nil {
		t.Fatal(err)
	}
	before := minutes(t, s)
	if len(before) != 2 {
		t.Fatalf("freeze computed %d minutes", len(before))
	}
	addN(t, s, t0.Add(500*time.Millisecond), 10, time.Second) // new stamps in the reused window
	addN(t, s, t0.Add(10*time.Minute), 5, time.Second)        // a window minute with nothing before
	_, _ = s.Rollup(t.Context(), t0.Add(time.Hour))
	after := minutes(t, s)
	if len(after) != 3 || after[0] != before[0] || after[1] != before[1] {
		t.Fatalf("frozen minutes changed: %+v -> %+v", before, after)
	}
	if h, _ := s.Health(t.Context()); h.HeldBackStep != 10 {
		t.Fatalf("held_back_step %d", h.HeldBackStep)
	}
}

// T-PRUNE-1: nothing is deleted while the clock is not synchronised, or before it has been for
// one prune interval; the horizon after a forward step of a year moves by real time only.
func TestPruneGuardedHorizon(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	addN(t, s, t0.Add(-4*24*time.Hour), 10, time.Second) // older than raw retention
	addN(t, s, t0, 10, time.Second)
	if r, _ := s.Prune(t.Context(), t0, false); r["ping_sample"] != 0 {
		t.Fatal("pruned without a synchronised clock")
	}
	if r, _ := s.Prune(t.Context(), t0, true); r["ping_sample"] != 0 {
		t.Fatal("pruned before one interval of synchronisation")
	}
	b.synced.Store(true)
	b.clk.Advance(PruneEvery)
	if r, _ := s.Prune(t.Context(), t0.Add(PruneEvery), true); r["ping_sample"] != 10 {
		t.Fatalf("pruned %d, want the 10 old samples", r["ping_sample"])
	}
	// a forward step of a year, then 10 min of writes stamped after it: the horizon moves 10 min
	year := t0.Add(365 * 24 * time.Hour)
	addN(t, s, year, 10, time.Second)
	b.clk.Advance(10 * time.Minute)
	if r, _ := s.Prune(t.Context(), year.Add(10*time.Minute), true); r["ping_sample"] != 0 {
		t.Fatalf("a forward step deleted %d samples", r["ping_sample"])
	}
	if h, _ := s.Health(t.Context()); h.SkippedClock < 1 {
		t.Fatalf("skipped_clock %d", h.SkippedClock)
	}
}

// T-RET-1, T-PRUNE-4, evidence rule (O-F04-223): a deleted speed test takes its corrections;
// the newest evidence event of a kind before 730 days stays; other old events go.
func TestPruneTablesAndEvidence(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	old := t0.Add(-800 * 24 * time.Hour)
	sp := minimalSpeed()
	sp.TS = old
	id, err := s.AddSpeedtest(t.Context(), sp)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.write(t.Context(), 1, func(w *wtx) error {
		_, err := w.s.exec("INSERT INTO speedtest_correction(speedtest_id, field, reason, ts) VALUES(?, 'x', 'y', ?)", id, store.MS(old))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for i, k := range []string{"mode_change", "mode_change", "x_kind"} {
		if _, err := s.AddEvent(t.Context(), store.Event{TS: old.Add(time.Duration(i) * time.Hour), Severity: "info", Source: "netd", Kind: k}); err != nil {
			t.Fatal(err)
		}
	}
	addN(t, s, t0, 1, time.Second) // newest rows are now, so the horizon is now − days
	b.synced.Store(true)
	_, _ = s.Prune(t.Context(), t0, true)
	b.clk.Advance(PruneEvery)
	r, err := s.Prune(t.Context(), t0, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = r
	c := b.raw(t)
	if n := queryCount(t, c, "speedtest_correction"); n != 0 {
		t.Fatalf("corrections left: %d", n)
	}
	if n := queryCount(t, c, "event WHERE kind = 'mode_change'"); n != 1 {
		t.Fatalf("evidence rows %d, want the newest one", n)
	}
	if n := queryCount(t, c, "event WHERE kind = 'x_kind'"); n != 0 {
		t.Fatalf("old plain event kept")
	}
}

// T-CAP-1: over the cap the oldest raw hours go until under it, never a dirty minute's samples,
// never another table; one event per run.
func TestSizeCap(t *testing.T) {
	b := newBed(t)
	o := b.opts()
	o.Profile.CapBytes = 16 << 10
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for h := range 6 {
		addN(t, s, t0.Add(time.Duration(h)*time.Hour), 1800, 2*time.Second)
	}
	_, _ = s.Rollup(t.Context(), t0.Add(5*time.Hour)) // the last hour stays dirty
	if _, err := s.Prune(t.Context(), t0, false); err != nil {
		t.Fatal(err)
	}
	h, _ := s.Health(t.Context())
	c := b.raw(t)
	left := queryCount(t, c, "ping_sample WHERE ts >= "+itoa(store.MS(t0.Add(5*time.Hour))))
	if left != 1800 {
		t.Fatalf("dirty hour lost samples: %d", left)
	}
	if !h.CapExceeded || queryCount(t, c, "ping_sample") != 1830 { // the last hour and the unsettled minute 4:59
		t.Fatalf("cap_exceeded %v, samples %d: only the dirty hour may stay", h.CapExceeded, queryCount(t, c, "ping_sample"))
	}
	if queryCount(t, c, "ping_minute") == 0 || queryCount(t, c, "event WHERE kind = 'db_size_cap_pruned'") != 1 {
		t.Fatal("minutes deleted or event count wrong")
	}
}
