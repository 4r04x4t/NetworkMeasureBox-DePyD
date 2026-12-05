//go:build !router

package chat

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/watch"
)

// /status: the line, the last outage, the newest result; "--" for what was not measured.
func TestStatus(t *testing.T) {
	b := newBed(t, "en")
	start := now().Add(-time.Hour)
	b.n.snap = watch.Snapshot{Line: "down", ClockSynced: true, Current: &watch.Outage{Start: start},
		Last: &watch.Outage{Start: start.Add(-time.Hour), Duration: 90 * time.Second, Ended: true}, SpeedRunning: true}
	b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: now().UnixMilli(), Status: "ok", Engine: "librespeed", DownBps: ptr(95_400_000)}}
	text := b.one("/status")
	for _, want := range []string{"Line: down since 2026-11-11 11:00", "Last outage: 2026-11-11 10:00, 1 min 30 s",
		"running now", "librespeed: 95.4 Mbit/s down, -- Mbit/s up, ping -- ms"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
	b.n.down = true
	if text := b.one("/status"); !strings.Contains(text, "nmbd does not answer") {
		t.Errorf("nmbd down: %q", text)
	}
	b.n.down = false
	b.n.snap = watch.Snapshot{Line: "up"}
	if text := b.one("/status"); !strings.Contains(text, "Line: up") || !strings.Contains(text, "not synchronised") {
		t.Errorf("unsynced: %q", text)
	}
}

// M-06 follow-up: /status shows an engine in a refusal pause with its end (UTC, HH:MM) and why;
// nothing when none is paused.
func TestStatusPausedEngine(t *testing.T) {
	b := newBed(t, "en")
	b.n.snap = watch.Snapshot{Line: "up", ClockSynced: true}
	if text := b.one("/status"); strings.Contains(text, "paused") {
		t.Fatalf("paused with none: %q", text)
	}
	until := time.Date(2026, 11, 11, 13, 7, 0, 0, time.UTC)
	b.n.paused = []nmbdctl.Paused{{Engine: "cloudflare", Reason: "server_refused", UntilMs: until.UnixMilli(), Until: until}}
	if text := b.one("/status"); !strings.Contains(text, "cloudflare: paused until 13:07 UTC (server refused)") {
		t.Fatalf("status: %q", text)
	}
}

// /results: the newest finished row per engine; a measured 0 is 0, not "--".
func TestResultsPerEngine(t *testing.T) {
	b := newBed(t, "en")
	if text := b.one("/results"); !strings.Contains(text, "no speed test result yet") {
		t.Fatalf("empty: %q", text)
	}
	ts := now().UnixMilli()
	b.n.rows = []nmbdctl.SpeedRow{
		{ID: 1, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(1), UpBps: ptr(1)},
		{ID: 2, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(250_000_000), UpBps: ptr(40_000_000), PingUs: ptr(0)},
		{ID: 3, TS: ts, Status: "skipped", Engine: "iperf3"},
		{ID: 4, TS: ts, Status: "error", Engine: "librespeed"},
	}
	text := b.one("/last")
	lines := strings.Split(text, "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "librespeed: not completed") ||
		lines[2] != "ookla: 250 Mbit/s down, 40.0 Mbit/s up, ping 0.0 ms (2026-11-11 12:00)" {
		t.Fatalf("results:\n%s", text)
	}
	b.n.rows = append(b.n.rows, nmbdctl.SpeedRow{ID: 5, TS: ts, Status: "ok", Engine: "ookla", DownBps: ptr(10_000_000)})
	if text := b.one("/results"); !strings.Contains(text, "ookla: 10.0 Mbit/s") {
		t.Fatalf("new row not read:\n%s", text)
	}
}

func TestOutages(t *testing.T) {
	b := newBed(t, "en")
	if text := b.one("/outages"); !strings.Contains(text, "no outage recorded") {
		t.Fatalf("empty: %q", text)
	}
	ms := now().UnixMilli()
	for i := range 7 {
		b.n.outages = append(b.n.outages, nmbdctl.OutageRow{ID: int64(i + 1), StartTS: ms - int64(10-i)*3_600_000,
			EndTS: ms - int64(10-i)*3_600_000 + 5000, DurationMs: 5000, Cause: "all_targets_lost"})
	}
	b.n.outages[6].Clock = "unsynced"
	b.n.open = &nmbdctl.OutageRow{StartTS: ms - 60_000, Cause: "x<b>"}
	text := b.one("/outages")
	lines := strings.Split(text, "\n")
	if len(lines) != 1+1+outagesShown || lines[1] != "2026-11-11 11:59: still down" ||
		lines[2] != "--: 5 s (no test target answered)" || !strings.HasPrefix(lines[3], "2026-11-11 07:00: 5 s") || !strings.HasPrefix(lines[6], "2026-11-11 04:00") {
		t.Fatalf("outages:\n%s", text)
	}
}

// /test asks nmbd once, says the job, follows it and sends its rows; a second /test while it
// runs is refused; nmbd's refusal is said with its reason.
func TestSpeedTestFlow(t *testing.T) {
	b := newBed(t, "en")
	for _, bad := range []string{"/test ookla all", "/test ook-la", "/test " + strings.Repeat("a", 17)} {
		if text := b.one(bad); !strings.Contains(text, "one engine at most") || b.n.runs != 0 {
			t.Fatalf("%s: %q", bad, text)
		}
	}
	if text := b.one("/speedtest OOKLA"); !strings.Contains(text, "started (job 1)") || !slices.Equal(b.n.engines, []string{"ookla"}) {
		t.Fatalf("start: %q %v", text, b.n.engines)
	}
	if text := b.one("/test"); !strings.Contains(text, "still running") || b.n.runs != 1 {
		t.Fatalf("second: %q, runs %d", text, b.n.runs)
	}
	b.n.mu.Lock()
	b.n.jobs[1] = nmbdctl.Job{ID: 1, State: nmbdctl.JobDone, Outcome: "ok", Rows: []nmbdctl.JobRow{
		{Engine: "librespeed", Status: "ok", DownBps: ptr(100_000_000), UpBps: ptr(20_000_000)},
		{Engine: "ookla", Status: "error", ReasonCode: "server_busy"}}}
	b.n.mu.Unlock()
	checkJobRowsSent(t, b)
	for _, c := range []struct {
		err       error
		cmd, want string
	}{
		{&nmbdctl.Refused{Reason: "not_configured"}, "/test", "refused (no speed test server is set)"},
		{&nmbdctl.Refused{Reason: "engine_missing"}, "/test nope", "refused (this engine is not on the box)"},
		{nmbdctl.ErrUnreachable, "/test", "nmbd does not answer"},
	} {
		b.n.runErr = c.err
		if text := b.one(c.cmd); !strings.Contains(text, c.want) {
			t.Fatalf("%v: %q", c.err, text)
		}
	}
}

// checkJobRowsSent: the finished job's rows are sent and remembered as the test's own for
// ownKeep.
func checkJobRowsSent(t *testing.T, b *bed) {
	t.Helper()
	b.drive()
	got := b.rec.take()
	if len(got) != 1 || !strings.Contains(got[0].Text, "job 1 finished") || !strings.Contains(got[0].Text, "librespeed: 100 Mbit/s down, 20.0 Mbit/s up") ||
		!strings.Contains(got[0].Text, "ookla: not completed (server_busy)") {
		t.Fatalf("result: %+v", got)
	}
	if !b.b.OwnResult("ok", ptr(100_000_000), ptr(20_000_000)) || b.b.OwnResult("ok", ptr(100_000_000), nil) {
		t.Error("the test's own rows are not remembered as they were")
	}
	b.clk.Advance(ownKeep)
	if b.b.OwnResult("ok", ptr(100_000_000), ptr(20_000_000)) {
		t.Error("an own row kept past ownKeep")
	}
}

// A job nmbd stops answering for is given up and said so.
func TestSpeedTestLost(t *testing.T) {
	b := newBed(t, "en")
	b.one("/test")
	b.n.mu.Lock()
	b.n.down = true
	b.n.mu.Unlock()
	b.drive()
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "no word of job 1") {
		t.Fatalf("lost: %+v", got)
	}
}

// The daily summary counts the window's outages and tests and lists each engine.
func TestSummary(t *testing.T) {
	b := newBed(t, "en")
	ms := now().UnixMilli()
	b.n.outages = []nmbdctl.OutageRow{
		{ID: 1, StartTS: ms - 30*3_600_000, EndTS: ms - 30*3_600_000 + 1000, DurationMs: 1000},
		{ID: 2, StartTS: ms - 3_600_000, EndTS: ms - 3_600_000 + 60_000, DurationMs: 60_000},
	}
	b.n.open = &nmbdctl.OutageRow{StartTS: ms - 30_000}
	b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: ms - 25*3_600_000, Status: "ok", Engine: "ookla"},
		{ID: 2, TS: ms - 3_600_000, Status: "ok", Engine: "ookla", DownBps: ptr(5_000_000)},
		{ID: 3, TS: ms - 1000, Status: "error", Engine: "librespeed"}}
	d, ok := b.b.Summary(context.Background(), now())
	if !ok {
		t.Fatal("no summary")
	}
	text := b.b.SummaryText(d, bottest.ChatA)
	for _, want := range []string{"Outages: 2, 1 min 30 s down in all", "Speed tests: 1 completed, 1 not completed", "ookla: 5.00 Mbit/s"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary lacks %q:\n%s", want, text)
		}
	}
	b.n.down = true
	if _, ok := b.b.Summary(context.Background(), now()); ok {
		t.Error("summary without nmbd")
	}
}
