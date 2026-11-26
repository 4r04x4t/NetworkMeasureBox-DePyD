package routerd

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
)

// Package M-02a-fix1 (KF-0500, KF-0501; device test 7 part 3), with M-01's engine and the fake
// clock: both targets are lost by timeout for 20.5 s, then answer. The requests of 19.5 s and
// 20.0 s are in flight when the request of 20.5 s is answered, and time out after it. They are
// in the outage's row, which so holds as many losses as the probe counted, and they are no
// episode of their own: one outage is one macro episode of each target.
func TestOutageRowHoldsTheLossesInFlight(t *testing.T) {
	b := newOutageBed(t, lineLost, true)
	done := b.begin()
	start := testStart().UnixMilli()
	b.run(20 * time.Second) // 41 rounds, the last sent at 20.0 s
	b.event("outage_start", 1)
	b.line.Store(lineAnswers)
	b.run(4 * time.Second)
	// (on a slow run the bed sends a round a few ms late or skips one, outagebed_test.go: the
	// end is the send time of the first answered round, that of 20.5 s or the one after it)
	end := values(t, b.event("outage_end", 1))
	dur := num(end["duration_ms"])
	if dur < 20_500 || dur > 21_020 {
		t.Fatalf("outage_end %v, want 20.5 s", end)
	}
	wantValues(t, "outage_end", end, map[string]any{"start_ts": start, "end_ts": start + dur, "duration_src": outage.SrcMono, "end": nil})
	code, rows, errOut := b.outages()
	if code != ExitOK || errOut != "" || len(rows) != 1 {
		t.Fatalf("--outages: exit %d, %v, stderr %q", code, rows, errOut)
	}
	lost := num(rows[0]["lost_timeout"])
	wantValues(t, "the row", rows[0], map[string]any{"id": 1, "end_ts": start + dur, "lost_unsendable": 0})
	if text := b.listFile(`"end_ts"`); !strings.Contains(text, `"cause":"all_targets_lost","lost_timeout":`+strconv.FormatInt(lost, 10)+`,"lost_unsendable":0`) ||
		strings.Count(text, "\n") != 2 {
		t.Fatalf("list file:\n%s", text)
	}
	b.eventually("the state file is empty again", func() bool { return len(b.state().Outages) == 0 })
	b.run(3 * TickPeriod)
	d := b.details(outage.LineUp)
	// the row holds every timeout the probe counted: all 41 rounds of both targets (42 when
	// the bed's switch came a round late)
	if lost != 2*41 && lost != 2*42 {
		t.Fatalf("the row counts %d timeouts", lost)
	}
	wantValues(t, "details", d, map[string]any{"outage_current": nil, "probe_lost_timeout": int(lost),
		"outages_today": "outages 1 line_macro 1 line_micro 0 target_macro 2 target_micro 0 since 2026-11-20T10:00:00Z"})
	b.stopOK(done)
}

// The independent check's case with M-01's engine at 250 ms (six requests in flight): both
// targets are lost by timeout for 20 s and answered once (the end), have no route for the next
// rounds and answer again. The requests of the last 1.5 s before the end time out after the end
// and during or after that small episode; they are the outage's all the same: the row holds
// every timeout the probe counted and no refused send, and each target has two episodes.
// (The bed can be a round late at this interval on a slow run, so nothing here is a fixed time.)
func TestOutageRowWithAnEpisodeAfterTheEnd(t *testing.T) {
	b := newOutageBed(t, lineLost, true)
	b.cfg.Interval = 250 * time.Millisecond
	done := b.begin()
	step := b.cfg.Interval
	b.steps(20*time.Second, step)
	b.event("outage_start", 1)
	b.line.Store(lineAnswers)
	b.steps(step, step)
	b.line.Store(lineNoRoute)
	b.steps(3*step, step)
	b.line.Store(lineAnswers)
	b.steps(5*time.Second+3*TickPeriod, step) // (the record of a later tick: it has every round)
	code, rows, errOut := b.outages()
	if code != ExitOK || errOut != "" || len(rows) != 1 {
		t.Fatalf("--outages: exit %d, %v, stderr %q", code, rows, errOut)
	}
	d := b.details(outage.LineUp)
	if num(d["probe_lost_timeout"]) < 2*80 || num(d["probe_lost_unsendable"]) < 2 {
		t.Fatalf("the bed's line was not lost and then refused: %v", d)
	}
	wantValues(t, "the row", rows[0], map[string]any{"lost_timeout": int(num(d["probe_lost_timeout"])), "lost_unsendable": 0})
	wantValues(t, "details", d, map[string]any{
		"outages_today": "outages 1 line_macro 1 line_micro 1 target_macro 2 target_micro 2 since 2026-11-20T10:00:00Z"})
	b.stopOK(done)
}

// A stop of nmbd while an ended outage's row still waits, with an engine that feeds nothing
// more at its stop: flush
// hands the held row to the list, to the recorder and to the log.
func TestOutageFlushHandsOverTheHeldRow(t *testing.T) {
	w := newWatchBed(t, true)
	inFlight := w.clk.Mono().Add(19 * time.Second)
	w.feed(result.LostUnsendable, 40)
	w.ow.flying = flyingAt{inFlight} // a request sent before the answer has no outcome
	w.feed(result.Answered, 1)
	if _, open := w.ow.det.Open(); open || w.ow.hasLast || len(w.ow.rows) != 0 {
		t.Fatalf("before the stop: open %v, last %+v, rows %v", open, w.ow.last, w.ow.rows)
	}
	w.ow.flush()
	if !w.ow.hasLast || len(w.ow.rows) != 1 || w.ow.rows[0].DurationMs != 20_000 || w.ow.rows[0].LostUnsendable != 40 || w.ow.rows[0].ID != 1 {
		t.Fatalf("after the stop: last %+v, rows %+v", w.ow.last, w.ow.rows)
	}
	w.ow.writeWaiting(w.ow.jobs)
	if text := w.listFile(`"end_ts"`); !strings.Contains(text, `"duration_ms":20000`) || len(w.state().Outages) != 0 {
		t.Fatalf("list file:\n%s", text)
	}
}

// R2-2 of the recheck: the daemon gives the detector a window for its interval (the requests
// of one echo timeout and three more: 6 at 500 ms, 9 at 250 ms, 18 at 100 ms), not the
// detector's default, and shows the results it could not count in send order, when there are any.
func TestOutageWindowAndUnordered(t *testing.T) {
	for interval, want := range map[time.Duration]int{500 * time.Millisecond: 6, 250 * time.Millisecond: 9, 100 * time.Millisecond: 18} {
		w := newWatchBed(t, false)
		cfg := *w.cfg
		cfg.Targets, cfg.Interval = cfg.Targets[:1], interval
		if got := w.dm.newOutage(&cfg).det.Window(); got != want {
			t.Errorf("interval %v: window %d, want %d", interval, got, want)
		}
	}
	w := newWatchBed(t, false)
	member := func() any {
		for _, m := range w.dm.outageMembers() {
			if m.Name == "outage_unordered" {
				return m.Value
			}
		}
		return nil
	}
	w.feed(result.Answered, 4)
	if v := member(); v != nil {
		t.Fatalf("outage_unordered %v with every result in its order", v)
	}
	// a result sent before one that is counted already: an engine that did not say it was in flight
	w.ow.feed(result.Result{Outcome: result.LostTimeout, TxMono: w.clk.Mono().Add(-time.Second), TxWallMs: w.clk.Wall().UnixMilli() - 1000})
	if v := member(); v != int64(1) {
		t.Fatalf("outage_unordered %v, want 1", v)
	}
}

// Package M-02a-fix2 (KF-0503) with M-01's engine: an outage is open, the probe stalls for
// 60 s (the clock moves, no round is sent), the first round after the stall times out, the
// next two are refused (no route) and then the line answers. The refused sends are known
// before that timeout: the outage ends where the probe stopped observing, and no row holds
// the stall. (The whole path once; this bed cannot tell the order of the two results apart,
// TestOutageWatchAsksForTheRequestsInFlight and the detector's own tests do.)
func TestOutageEndsAtAStallOfTheProbe(t *testing.T) {
	b := newOutageBed(t, lineLost, true)
	done := b.begin()
	b.run(20 * time.Second)
	b.event("outage_start", 1)
	before := b.sent()
	b.clk.Advance(time.Minute) // the stall: the engine skips these rounds
	b.began = b.began.Add(time.Minute)
	b.eventually("the round after the stall is sent", func() bool { return b.sent() >= before+uint64(len(b.cfg.Targets)) })
	b.settle()
	b.line.Store(lineNoRoute) // the round of the wake-up times out; the next two are refused at once
	b.run(time.Second)
	b.line.Store(lineAnswers)
	b.run(5*time.Second + 3*TickPeriod)
	code, rows, errOut := b.outages()
	if code != ExitOK || errOut != "" || len(rows) != 1 {
		t.Fatalf("--outages: exit %d, %v, stderr %q", code, rows, errOut)
	}
	if dur := num(rows[0]["duration_ms"]); rows[0]["end"] != outage.EndProbeStopped || dur < 18_000 || dur > 20_100 {
		t.Fatalf("the row: %v, want it ended where the probe stopped, about 20 s long", rows[0])
	}
	d := b.details(outage.LineUp)
	if num(d["outage_gaps"]) != 2 || num(d["probe_ticks_skipped"]) == 0 {
		t.Fatalf("details: outage_gaps %v (want one for each target), probe_ticks_skipped %v", d["outage_gaps"], d["probe_ticks_skipped"])
	}
	b.stopOK(done)
}

// flyingAt is an engine with one request in flight for every target, sent at the time given.
type flyingAt struct{ tx clock.Mono }

func (f flyingAt) OldestInFlight(int) clock.Mono { return f.tx }

func (f flyingAt) InFlightAfter(_ int, after clock.Mono) clock.Mono {
	if f.tx.After(after) {
		return f.tx
	}
	return clock.Mono{}
}

// The detector's two questions reach the engine through the watch: with the first request
// after a hole in flight, a refused send behind it shows the hole (package M-02a-fix2).
func TestOutageWatchAsksForTheRequestsInFlight(t *testing.T) {
	w := newWatchBed(t, false)
	w.feed(result.LostUnsendable, 40)
	w.clk.Advance(time.Minute)
	w.ow.flying = flyingAt{w.clk.Mono()} // the first request after the stall, in flight
	w.feed(result.LostUnsendable, 1)
	if _, open := w.ow.det.Open(); open || !w.ow.hasLast || w.ow.last.End != outage.EndProbeStopped || w.ow.last.DurationMs != 19_500 ||
		w.ow.det.Counts().Gaps != 1 {
		t.Fatalf("open %v, last %+v, counts %+v", open, w.ow.last, w.ow.det.Counts())
	}
}
