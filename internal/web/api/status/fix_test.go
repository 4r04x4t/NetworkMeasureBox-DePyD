//go:build !router

package status

import (
	"errors"
	"testing"
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/outage"
	"nmb/internal/speed/runner"
)

// Verify B2: one failed read does not hide the speed rows until the next row comes.
func TestS02a_SpeedReadFailThenRecover(t *testing.T) {
	b := newBed(t, 0, false)
	b.rows.add(okRow(1))
	b.view.Step()
	b.rows.mu.Lock()
	b.rows.err = errors.New("eio")
	b.rows.mu.Unlock()
	b.rows.add(okRow(2))
	b.step()
	if b.status()["latest_speedtest"] != nil {
		t.Fatal("broken store: latest not null")
	}
	b.rows.mu.Lock()
	b.rows.err = nil
	b.rows.mu.Unlock()
	b.step()
	l, _ := b.status()["latest_speedtest"].(map[string]any)
	if l == nil || l["id"] != 2.0 {
		t.Fatalf("not recovered: %v", l)
	}
}

// M1, KF-0104: outages present but no minute measured: availability and counts stay null.
func TestS02a_OutagesWithoutMinutesNull(t *testing.T) {
	b := newBed(t, 1, true)
	w := b.clk.Wall().UnixMilli()
	b.pr.outages = []outage.Row{{ID: 1, StartTS: w - 600_000, EndTS: w - 300_000, DurationMs: 300_000, Cause: "Unreachable"}}
	b.view.Step()
	m := b.status()
	if m["uptime_pct"] != nil || m["outages_count"] != nil || m["total_outage_sec"] != nil {
		t.Fatalf("figures from outages without minutes: %v %v %v", m["uptime_pct"], m["outages_count"], m["total_outage_sec"])
	}
}

// M1: a runner without a schedule: scheduler_status {available:false} only; with one, next_run_ts.
func TestS02a_SchedulerStatus(t *testing.T) {
	b := newBed(t, 0, false)
	b.st = runner.Status{IntervalS: 0, NextRunTS: 123}
	b.view.Step()
	s := b.status()["scheduler_status"].(map[string]any)
	if len(s) != 1 || s["available"] != false {
		t.Fatalf("no schedule: %v", s)
	}
	b.st = runner.Status{IntervalS: 3600, NextRunTS: 1_796_300_000_000}
	b.step()
	s = b.status()["scheduler_status"].(map[string]any)
	if s["available"] != true || s["next_run_ts"] != 1_796_300_000_000.0 {
		t.Fatalf("schedule: %v", s)
	}
}

// fillMinutes gives n minutes of every target, all answered, ending now.
func fillMinutes(b *bed, n int) {
	for range n {
		b.clk.Advance(time.Minute)
		b.pr.tick(b.clk.Wall().UnixMilli(), 60, 0, 10_000)
		b.view.b.minutes.collect(b.pr.targets, b.clk.Wall().UnixMilli())
	}
}

// M1: an open outage is counted in the figures.
func TestS02a_OpenOutageCounted(t *testing.T) {
	b := newBed(t, 1, true)
	fillMinutes(b, 30)
	w := b.clk.Wall().UnixMilli()
	b.pr.open = &outage.Row{ID: 1, StartTS: w, Cause: "Unreachable"}
	for range 10 { // nothing answered since the start of the outage
		b.clk.Advance(time.Minute)
		b.pr.tick(b.clk.Wall().UnixMilli(), 60, 60, 0)
		b.view.b.minutes.collect(b.pr.targets, b.clk.Wall().UnixMilli())
	}
	b.view.Step()
	m := b.status()
	if m["outages_count"] != 1.0 || m["total_outage_sec"].(float64) <= 0 {
		t.Fatalf("open outage not counted: %v %v", m["outages_count"], m["total_outage_sec"])
	}
}

// M1: only outages reaching into the 24-h window are read for the figures.
func TestS02a_OutageWindowFilter(t *testing.T) {
	start := int64(1_000_000_000)
	rows := []outage.Row{{ID: 1, StartTS: start - 9000, EndTS: start - 1}, {ID: 2, StartTS: start - 10, EndTS: start + 5}}
	got, partial := readOutages(func(after int64, limit int) OutagePage {
		var p OutagePage
		for _, r := range rows {
			if r.ID > after {
				p.Rows = append(p.Rows, r)
			}
		}
		return p
	}, start)
	if len(got) != 1 || got[0].ID != 2 || partial {
		t.Fatalf("%+v partial %v", got, partial)
	}
}

// M3: a full outage list whose oldest row is inside the window makes the outage figures null.
func TestS02a_OutageListFullIsPartial(t *testing.T) {
	b := newBed(t, 1, true)
	fillMinutes(b, 30)
	w := b.clk.Wall().UnixMilli()
	for i := range outagePageRows {
		s := w - int64(outagePageRows-i)*20_000
		b.pr.outages = append(b.pr.outages, outage.Row{ID: int64(i) + 1, StartTS: s, EndTS: s + 10_000, DurationMs: 10_000, Cause: "Unreachable"})
	}
	b.view.Step()
	m := b.status()
	if m["uptime_pct"] != nil || m["outages_count"] != nil || m["total_outage_sec"] != nil {
		t.Fatalf("undercount shown: %v %v", m["outages_count"], m["uptime_pct"])
	}
	if m["ping"].(map[string]any)["loss_pct"] == nil {
		t.Fatal("ping figures lost too")
	}
}

// M1: the ring drops minutes older than 24 h and keeps at most maxMinutes rows.
func TestS02a_RingTrims(t *testing.T) {
	var r minuteRing
	ts := []engine.TargetReading{{HasLast: true, Last: minute.Summary{Minute: 1000, Sent: 1}}}
	r.collect(ts, 1000*minuteMs)
	ts[0].Last.Minute = 1000 + windowMs/minuteMs + 2
	r.collect(ts, ts[0].Last.Minute*minuteMs)
	if len(r.rows) != 1 || r.rows[0].TS != ts[0].Last.Minute*minuteMs {
		t.Fatalf("age trim: %+v", r.rows)
	}
	var big minuteRing
	many := make([]engine.TargetReading, maxTargets)
	for m := int64(1); m <= windowMs/minuteMs+10; m++ {
		for i := range many {
			many[i] = engine.TargetReading{HasLast: true, Last: minute.Summary{Minute: m, Sent: 1}}
		}
		big.collect(many, 0) // wall 0: no age trim, only the row cap
	}
	if len(big.rows) != maxMinutes {
		t.Fatalf("row cap: %d, want %d", len(big.rows), maxMinutes)
	}
}

// M2: figures.Compute over a full ring of 16 targets; generous bound, the time is logged.
func TestS02a_FiguresTimingFullRing(t *testing.T) {
	b := newBed(t, engine.MaxTargets, true)
	fillMinutes(b, windowMs/minuteMs)
	f := b.view.feed.Load()
	start := time.Now()
	const n = 5
	for range n {
		b.view.figures(f, b.clk.Wall().UnixMilli())
	}
	per := time.Since(start) / n
	t.Logf("figures over %d minutes of %d targets: %v per compute", len(b.view.b.minutes.rows), engine.MaxTargets, per)
	if len(b.view.b.minutes.rows) < 1440*engine.MaxTargets || per > 2*time.Second {
		t.Fatalf("rows %d, %v per compute", len(b.view.b.minutes.rows), per)
	}
}

// M3: a full list whose oldest row ended before the window is complete for the window.
func TestS02a_OutageListFullOldestOutsideNotPartial(t *testing.T) {
	start := int64(1_000_000_000)
	var rows []outage.Row
	for i := range outagePageRows {
		s := start - 50_000 + int64(i)*1000
		rows = append(rows, outage.Row{ID: int64(i) + 1, StartTS: s, EndTS: s + 500})
	}
	rows[0].StartTS, rows[0].EndTS = start-90_000, start-80_000
	read := func(after int64, limit int) OutagePage {
		var p OutagePage
		for _, r := range rows {
			if r.ID > after && len(p.Rows) < limit {
				p.Rows = append(p.Rows, r)
			}
		}
		return p
	}
	if _, partial := readOutages(read, start); partial {
		t.Fatal("full list with its oldest row outside the window marked partial")
	}
	rows[0].EndTS = start + 1
	if _, partial := readOutages(read, start); !partial {
		t.Fatal("full list with its oldest row inside the window not partial")
	}
}

func TestS02a_LineSinceSeededOnRestart(t *testing.T) {
	b := newBed(t, 1, true)
	b.view.d.InitialLine = func(state string, wall int64) (int64, bool) {
		if state == outage.LineUp {
			return wall - 3_600_000, true
		}
		return 0, false
	}
	b.pr.line = outage.LineUnknown
	b.view.Step()
	b.pr.line = outage.LineUp
	b.step()
	wantSeed := float64(b.clk.Wall().UnixMilli() - 3_600_000)
	if got := b.status()["line"].(map[string]any)["since_ts"]; got != wantSeed {
		t.Fatalf("seeded up since_ts = %v, want %v", got, wantSeed)
	}
	b.pr.line = outage.LineDown
	b.step()
	wantDown := float64(b.clk.Wall().UnixMilli())
	if got := b.status()["line"].(map[string]any)["since_ts"]; got != wantDown {
		t.Fatalf("transitioned down since_ts = %v, want %v", got, wantDown)
	}

	b2 := newBed(t, 1, true)
	b2.view.d.InitialLine = func(_ string, wall int64) (int64, bool) { return wall + 1000, true }
	b2.pr.line = outage.LineDown
	b2.view.Step()
	wantNow := float64(b2.clk.Wall().UnixMilli())
	if got := b2.status()["line"].(map[string]any)["since_ts"]; got != wantNow {
		t.Fatalf("future initial seed not rejected: %v, want %v", got, wantNow)
	}
}
