package routerd

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/testbed/tier"
)

// schedLineBed is the outage bed with the speed runner on a stub engine: the schedule reads the
// line state from the daemon's own outage engine (no seam), one-minute interval, first start due
// 20 s after the daemon's start.
func schedLineBed(t *testing.T, line int32, eng *stubEngine) *outageBed {
	t.Helper()
	b := newOutageBed(t, line, false)
	dir := filepath.Join(t.TempDir(), "conf")
	mkdirMode(t, dir, 0o755)
	writeFile(t, filepath.Join(dir, speedconf.FileName), confScheduled+"iperf3_interval_min = 1\n", 0o644)
	b.speed = SpeedDeps{Enabled: true, Listening: func() (int, error) { return 0, nil },
		Config: func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: dir, Owner: b.uid}) },
		Run:    RunDeps{Engine: eng, EngineVersion: "t", Dial: noDial, Links: stubLinks{}, FirstDelay: 20 * time.Second}}
	b.extraTimers = 1
	return b
}

// M04B-R5 (KF-0159) through the daemon: with the line down by the outage engine's own decision,
// the due scheduled test is not started, the record shows the hold and its count, and the hold
// is a skipped row, not a failed test; when the line answers again, the next try starts the test.
// (The schedule's goroutine is not in step with the bed's clock, so the test waits for what it
// expects, a tick at a time.)
func TestScheduleWaitsForTheLine(t *testing.T) {
	eng := &stubEngine{}
	b := schedLineBed(t, lineNoRoute, eng)
	done := b.begin()
	b.run(21 * time.Second) // the outage opens after 15 s; the schedule is due at 20 s
	var d map[string]any
	// the first try may still see the run of losses before the outage opened (losing); the tries
	// go on every minute, and one of them sees the line down
	b.eventually("the record shows the hold of a line that is down", func() bool {
		b.run(TickPeriod)
		d = b.record().details()
		return d["speed_sched_last_reason"] == "line_down"
	})
	if d["line"] != "down" || d["speed_sched_last"] != "held" || d["speed_sched_runs"] != 0.0 || d["speed_last_status"] != nil || eng.count() != 0 {
		t.Fatalf("line down: %v, %d engine runs", d, eng.count())
	}
	code, rows, _ := runResults(t, b.bed)
	if code != ExitOK || !containsAll(rows, `"status":"skipped_busy"`, `"reason_code":"line_down"`, `"trigger":"schedule"`) ||
		strings.Contains(rows, `"status":"ok"`) || strings.Contains(rows, `"status":"error"`) {
		t.Fatalf("results %d %q", code, rows)
	}
	b.line.Store(lineAnswers)
	b.eventually("the scheduled test ran and the record shows it", func() bool {
		b.run(TickPeriod)
		d = b.record().details()
		return eng.count() == 1 && d["speed_sched_last"] == "ok" && d["line"] == "up"
	})
	if d["speed_sched_runs"] != 1.0 || d["speed_last_status"] != "ok" {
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
