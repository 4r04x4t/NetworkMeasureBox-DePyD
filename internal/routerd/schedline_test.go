package routerd

import (
	"net/netip"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/speed/sched"
	"nmb/internal/testbed/tier"
)

// schedLineBed is the outage bed with the speed runner on a stub engine: the schedule reads the
// line state from the daemon's own outage engine (no seam). The interval is the default hour (so
// a held start is tried again every 5 min and a second job cannot come within the test), the
// first start is due 20 s after the daemon's start.
func schedLineBed(t *testing.T, line int32, eng *stubEngine) *outageBed {
	t.Helper()
	b := newOutageBed(t, line, false)
	dir := filepath.Join(t.TempDir(), "conf")
	mkdirMode(t, dir, 0o755)
	writeFile(t, filepath.Join(dir, speedconf.FileName), confScheduled, 0o644)
	b.speed = SpeedDeps{Enabled: true, Listening: func() (int, error) { return 0, nil },
		Config: func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: dir, Owner: b.uid}) },
		Run:    RunDeps{Engine: eng, EngineVersion: "t", Dial: noDial, Links: stubLinks{}, FirstDelay: 20 * time.Second}}
	b.extraTimers = 1
	return b
}

// M04B-R5 (KF-0159) through the daemon: with the line down by the outage engine's own decision,
// the due scheduled test is not started, the record shows the hold and its count, and the hold
// is a skipped row, not a failed test; when the line answers again, the next try starts the test.
func TestScheduleWaitsForTheLine(t *testing.T) {
	eng := &stubEngine{}
	b := schedLineBed(t, lineNoRoute, eng)
	done := b.begin()
	b.run(21 * time.Second) // the outage opens after 15 s; the schedule is due at 20 s
	var d map[string]any
	b.eventually("the record shows the hold", func() bool {
		b.run(TickPeriod)
		d = b.record().details()
		return d["speed_sched_last"] == "held"
	})
	if d["line"] != "down" || d["speed_sched_last_reason"] != "line_down" || d["speed_sched_skip_line_down"] != 1.0 ||
		d["speed_sched_skip_line_losing"] != nil || d["speed_sched_runs"] != 0.0 || d["speed_last_status"] != nil || eng.count() != 0 {
		t.Fatalf("line down: %v, %d engine runs", d, eng.count())
	}
	code, rows, _ := runResults(t, b.bed)
	if code != ExitOK || strings.Count(rows, "\n") != 1 || !containsAll(rows, `"status":"skipped_busy"`, `"reason_code":"line_down"`, `"trigger":"schedule"`) {
		t.Fatalf("results %d %q", code, rows)
	}
	b.line.Store(lineAnswers)
	b.eventually("the scheduled test ran and the record shows it", func() bool {
		b.run(TickPeriod)
		d = b.record().details()
		return eng.count() == 1 && d["speed_sched_last"] == "ok"
	})
	if d["line"] != "up" || d["speed_sched_runs"] != 1.0 || d["speed_last_status"] != "ok" || d["speed_sched_skip_line_down"] != 1.0 ||
		d["speed_sched_skip_line_losing"] != nil || d["outage_gaps"] != nil {
		t.Fatalf("line up again: %v", d)
	}
	b.stopOK(done)
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

// M04B-R17: the probe keeps measuring while a speed test runs: the engine's run here ends only
// once the probe has sent two more rounds, and the line stays up through it.
func TestProbeMeasuresDuringATest(t *testing.T) {
	eng := &stubEngine{}
	b := schedLineBed(t, lineAnswers, eng)
	var before, after atomic.Uint64
	limit := tier.RealDeadline(t, waitLimit).Done()
	eng.during = func() {
		before.Store(b.sent())
		for after.Store(before.Load()); after.Load() < before.Load()+4; after.Store(b.sent()) { // two rounds of two targets
			select {
			case <-limit:
				return
			default:
				runtime.Gosched()
			}
		}
	}
	b.loose = true // the test in flight has its own timers
	done := b.begin()
	var d map[string]any
	b.eventually("the scheduled test ended and the record shows it", func() bool {
		b.run(TickPeriod)
		d = b.record().details()
		return d["speed_sched_last"] == "ok"
	})
	if after.Load() < before.Load()+4 || eng.count() != 1 {
		t.Fatalf("the probe sent %d requests while the test ran (engine runs: %d)", after.Load()-before.Load(), eng.count())
	}
	if d["line"] != "up" || d["speed_sched_runs"] != 1.0 || d["outages_today"] == nil || strings.Contains(b.out.String(), `"event":"outage_start"`) {
		t.Fatalf("record %v", d)
	}
	b.stopOK(done)
}

// optionalMembers are members of the record that a daemon in one state does not all show at once
// (a running job, both outage rows, the write faults, a synced clock, a stamped build).
func optionalMembers() []string {
	return []string{"speed_job_id", "speed_last_reason", "speed_last_up_bps", "speed_last_ts", "speed_last_run_ts", "speed_next_run_ts",
		"speed_sched_last_reason", "usage_unknown_reason", "outage_current", "outage_last", "outage_write_errors", "outage_unwritten",
		"outage_gaps", "clock_synced", "revision", "commit_time", "probe_send_error", "probe_minute", "probe_store",
		"probe_1", "probe_1_why", "probe_2", "probe_2_why", "probe_3", "probe_3_why", "probe_4", "probe_4_why"}
}

// counterAllowance stands for the probe's and the store's counters that are shown only when they
// are not 0 (lost stamps, dropped lines, write faults): the test's daemon has none of them.
const counterAllowance = 10

// Round 2, F5: the fullest record fits the status client's bound. The record is the daemon's own
// after an outage, a held start and a scheduled test, with the probe at the router's four
// targets; to it are added every skip counter and every optional member it does not show in that
// state. Nothing of it is dropped by the client, and the sum stays under maxDetailMembers.
func TestRecordFitsTheClient(t *testing.T) {
	eng := &stubEngine{}
	b := schedLineBed(t, lineNoRoute, eng)
	b.cfg.Targets = []netip.Addr{probeA, probeB, netip.MustParseAddr("203.0.113.9"), netip.MustParseAddr("192.0.2.77")}
	done := b.begin()
	b.run(21 * time.Second)
	b.line.Store(lineAnswers)
	var a answer
	b.eventually("the record after the scheduled test", func() bool {
		b.run(TickPeriod)
		a = b.record()
		return a.details()["speed_sched_last"] == "ok" && a.details()["outage_last"] != nil
	})
	d := a.details()
	skips, absent := 0, 0
	for name := range d {
		if strings.HasPrefix(name, "speed_sched_skip_") {
			skips++
		}
	}
	for _, name := range optionalMembers() {
		if d[name] == nil {
			absent++
		}
	}
	fullest := len(d) + (sched.NHolds - skips) + absent + counterAllowance
	t.Logf("the record has %d members; with every skip counter, optional member and counter: %d (bound %d)", len(d), fullest, maxDetailMembers)
	if a.DetailsDropped != 0 || d["probe_4_total"] == nil || fullest > maxDetailMembers-8 {
		t.Fatalf("%d members, %d dropped, the fullest %d against the bound %d (a margin of 8 is wanted)", len(d), int(a.DetailsDropped), fullest, maxDetailMembers)
	}
	if n := len(schedDetails(runner.SchedStatus{State: "refused", Reason: "config_invalid", Key: "k", Issue: "type", Line: 3, Last: "held",
		LastReason: "busy", Runs: 1, Skips: [sched.NHolds]uint64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}})); n != 22 {
		t.Errorf("the schedule's fullest part has %d members", n)
	}
	b.stopOK(done)
}
