package routerd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/sandbox"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// stubEngine is the engine of the daemon tests: it measures at once, or waits for its context
// while block is set.
type stubEngine struct {
	mu    sync.Mutex
	block bool
	runs  int
	start chan struct{}
	// hold, when set, is waited for instead of the context: an engine deaf to its cancel (DIAG-1)
	hold <-chan struct{}
	// during, when set, runs inside each Run (what happens while a test runs).
	during func()
}

func (e *stubEngine) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs
}

func (e *stubEngine) Code() string { return "iperf3" }

func (e *stubEngine) Run(ctx context.Context, _ speed.Request) (speed.Result, error) {
	e.mu.Lock()
	e.runs++
	block, during := e.block, e.during
	e.mu.Unlock()
	if during != nil {
		during()
	}
	if block {
		e.start <- struct{}{}
		if e.hold != nil {
			<-e.hold
		} else {
			<-ctx.Done()
		}
	}
	down, streams := 50e6, 4
	return speed.Result{DownBps: &down, Down: &speed.Outcome{Measured: true}, Streams: &streams,
		Usage: speed.Usage{BytesDown: 4096}, CPU: speed.CPU{Known: true}, RawJSON: []byte(`{"engine_version":"t"}`)}, nil
}

// stubLinks: one wired link, a counter that cannot be read.
type stubLinks struct{}

func (stubLinks) Route(int) (string, error) { return "wan0", nil }
func (stubLinks) Facts(string) (budget.Facts, error) {
	return budget.Facts{Class: budget.ClassWired}, nil
}
func (stubLinks) Bytes(string) (uint64, error)                 { return 0, errors.New("none") }
func noDial(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") }

// runBed is a speed bed whose daemon has the runner with the stub engine and the settings text.
func runBed(t *testing.T, conf string, eng *stubEngine, first time.Duration) *bed {
	t.Helper()
	b := speedBed(t, 0, false)
	dir := filepath.Join(t.TempDir(), "conf")
	mkdirMode(t, dir, 0o755)
	writeFile(t, filepath.Join(dir, speedconf.FileName), conf, 0o644)
	b.speed.Config = func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: dir, Owner: b.uid}) }
	b.speed.Run = RunDeps{Engine: eng, EngineVersion: "t", Dial: noDial, Links: stubLinks{}, FirstDelay: first, line: lineUp}
	return b
}

// schedRecord is the record's details once the daemon's first record (the one of its start) is
// there: the clock is not moved for it.
func (b *bed) schedRecord() map[string]any {
	b.t.Helper()
	var d map[string]any
	b.eventually("the record shows the schedule", func() bool {
		d = b.record().details()
		return d["speed_sched_state"] != nil
	})
	return d
}

// lineUp is the line state of a bed without the probe (the tests' seam of RunDeps).
func lineUp() string { return "up" }

// confOneServer: a server and nothing else: the schedule is off (brief M-04b D1). confScheduled
// switches it on.
const (
	confOneServer = "[iperf]\ntarget_host = 192.0.2.10\nduration = 3\n"
	confScheduled = confOneServer + "automated_enabled = true\n[speedtest]\nschedule_jitter_pct = 0\n"
)

// stepClock is the bed's clock for the client: each of its sleeps moves the fake clock by
// exactly that much (the daemon sees the time pass as the client waits).
type stepClock struct{ *tclock.FakeClock }

func (c stepClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.Advance(d)
	runtime.Gosched()
	return nil
}

// runCLI runs the speed test client against the bed.
func runCLI(t *testing.T, b *bed, cancel bool) (code int, out, errOut string) {
	t.Helper()
	var o bytes.Buffer
	e := &syncBuf{}
	done := make(chan int, 1)
	go func() {
		done <- speedBody(SpeedDepsCLI{Clock: stepClock{b.clk}, Folder: b.folder(), Out: &o, Stderr: e, Cancel: cancel})
	}()
	select {
	case code = <-done:
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatal("the speed test client did not return")
	}
	return code, o.String(), e.String()
}

// M04A-R4, R7, R13: nmbd --speedtest asks the daemon, waits for the job and prints its row; the
// row is in --results; the status record shows the last result.
func TestSpeedTestThroughTheDaemon(t *testing.T) {
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	done := b.start()
	code, out, errOut := runCLI(t, b, false)
	if code != ExitOK || errOut != "" {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &s); err != nil || s["status"] != "ok" || s["down_bps"] != 50e6 || s["stored"] != true {
		t.Fatalf("line %q: %v", out, err)
	}
	code, rows, _ := runResults(t, b)
	if code != ExitOK || !strings.Contains(rows, `"trigger":"manual"`) || !strings.Contains(rows, `"engine":"iperf3"`) {
		t.Fatalf("results %d %q", code, rows)
	}
	checkSpeedRecord(t, b)
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// checkSpeedRecord: the status record shows the last result and the schedule; the log has the
// runner's line.
func checkSpeedRecord(t *testing.T, b *bed) {
	t.Helper()
	b.eventually("the record shows the run", func() bool {
		b.clk.Advance(TickPeriod)
		d := b.record().details()
		return d["speed_last_status"] == "ok" && d["speed_last_down_bps"] == 50e6 && d["speed_state"] == "idle"
	})
	d := b.record().details()
	// a server alone switches no schedule on (brief M-04b D1): off, no next start, nothing ran
	if d["speed_interval_s"] != 3600.0 || d["speed_next_run_ts"] != nil || d["speed_last_cpu_limited"] != false ||
		d["speed_sched_state"] != "off" || d["speed_sched_next_in_s"] != nil || d["speed_sched_runs"] != 0.0 {
		t.Errorf("details %v", d)
	}
	if !strings.Contains(b.out.String(), `"event":"speedtest_result"`) {
		t.Error("no speedtest_result line")
	}
}

// M04A-R3, M04B-R13, R16: the daemon's schedule runs a job by itself; the row has the trigger
// schedule in nmbd --results, and the record shows the schedule: its state, the time to the next
// start from the monotonic clock, the last outcome, the count. The bed's clock is not synced, so
// no wall time of the schedule is shown.
func TestScheduledRunThroughTheDaemon(t *testing.T) {
	b := runBed(t, confScheduled, &stubEngine{}, time.Minute)
	done := b.start()
	if d := b.schedRecord(); d["speed_sched_state"] != "waiting" || d["speed_sched_next_in_s"] != 60.0 || d["speed_sched_last"] != nil {
		t.Fatalf("before the first job: %v", d)
	}
	b.clk.Advance(time.Minute)
	b.eventually("the scheduled row", func() bool {
		code, rows, _ := runResults(t, b)
		return code == ExitOK && strings.Contains(rows, `"trigger":"schedule"`) && !strings.Contains(rows, `"trigger":"manual"`)
	})
	var passed time.Duration // the record is the loop's: it is built at a tick
	b.eventually("the record shows the job", func() bool {
		b.clk.Advance(TickPeriod)
		passed += TickPeriod
		return b.record().details()["speed_sched_last"] == "ok"
	})
	checkSchedRecord(t, b.record().details(), passed)
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// checkSchedRecord: the record after one scheduled job, at most passed after it.
func checkSchedRecord(t *testing.T, d map[string]any, passed time.Duration) {
	t.Helper()
	age, _ := d["speed_sched_last_age_s"].(float64)
	if d["speed_sched_state"] != "waiting" || d["speed_sched_next_in_s"] != 3600-age || d["speed_sched_runs"] != 1.0 {
		t.Errorf("after the job: %v", d)
	}
	if age <= 0 || age > passed.Seconds() || d["speed_next_run_ts"] != nil || d["speed_last_run_ts"] != nil {
		t.Errorf("after the job (%v passed): %v", passed, d)
	}
	for name := range d {
		if strings.HasPrefix(name, "speed_skip_") {
			t.Errorf("a skip counter of 0 is shown: %s", name)
		}
	}
}

// M04B-R1, R13: a mistyped schedule key in nmb.conf: the record says refused, config_invalid and
// the key; nothing is scheduled.
func TestScheduleRefusedInTheRecord(t *testing.T) {
	for name, c := range map[string]struct {
		conf string
		want map[string]any
	}{
		"a mistyped window": {confScheduled + "schedule_quiet = 22-6\n",
			map[string]any{"speed_sched_key": "speedtest.schedule_quiet", "speed_sched_issue": "type", "speed_sched_line": 7.0}},
		"a line that is not UTF-8 (round 2, F1)": {confScheduled + "schedule_mode = manual\xa0\n",
			map[string]any{"speed_sched_key": nil, "speed_sched_issue": "encoding", "speed_sched_line": 7.0}},
		"the section in another case": {"[Speedtest]\nschedule_mode = manual\n" + confScheduled,
			map[string]any{"speed_sched_key": nil, "speed_sched_issue": "section_name", "speed_sched_line": 1.0}},
	} {
		eng := &stubEngine{}
		b := runBed(t, c.conf, eng, time.Minute)
		done := b.start()
		b.clk.Advance(time.Hour)
		var d map[string]any
		b.eventually("a record after the hour", func() bool { // the record is the loop's: built at a tick
			b.clk.Advance(TickPeriod)
			d = b.record().details()
			return d["speed_sched_state"] != nil
		})
		if d["speed_sched_state"] != "refused" || d["speed_sched_reason"] != "config_invalid" || d["speed_sched_next_in_s"] != nil || eng.count() != 0 {
			t.Errorf("%s: details %v, %d engine runs", name, d, eng.count())
		}
		for member, want := range c.want {
			if d[member] != want {
				t.Errorf("%s: %s is %v, want %v", name, member, d[member], want)
			}
		}
		// a person's test is not held by the schedule's refusal
		if code, out, errOut := runCLI(t, b, false); code != ExitOK || eng.count() != 1 {
			t.Errorf("%s: a person's test: exit %d out %q err %q", name, code, out, errOut)
		}
		if b.stop(done, syscall.SIGTERM) != ExitOK {
			t.Fatal("unclean stop")
		}
	}
}

// M04B-R5 (D9): a daemon without the probe has no outage engine: the line is not known, and the
// schedule starts nothing (fail closed); a person's test still runs.
func TestScheduleLineNotWatched(t *testing.T) {
	eng := &stubEngine{}
	b := runBed(t, confScheduled, eng, time.Minute)
	b.speed.Run.line = nil // no seam: the daemon's own source, and this bed has no probe
	done := b.start()
	b.clk.Advance(time.Minute)
	var d map[string]any
	b.eventually("the record shows the hold", func() bool {
		b.clk.Advance(TickPeriod)
		d = b.record().details()
		return d["speed_sched_last"] == "held"
	})
	if d["speed_sched_last_reason"] != "line_unknown" || d["speed_skip_line_unknown"] != 1.0 || d["speed_sched_runs"] != 0.0 ||
		d["line"] != nil || eng.count() != 0 {
		t.Fatalf("details %v, %d engine runs", d, eng.count())
	}
	if code, out, errOut := runCLI(t, b, false); code != ExitOK || eng.count() != 1 {
		t.Fatalf("a person's test: exit %d out %q err %q", code, out, errOut)
	}
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// M04B-R11 (D6): a crash loop is no traffic generator: twenty starts of the daemon on one stick,
// each ended 59 minutes after it began, start no test.
func TestCrashLoopStartsNoTest(t *testing.T) {
	eng := &stubEngine{}
	b := runBed(t, confScheduled, eng, 0)
	for range 20 {
		done := b.start()
		if d := b.schedRecord(); d["speed_sched_state"] != "waiting" || d["speed_sched_next_in_s"] != 3600.0 {
			t.Fatalf("after a start: %v", d)
		}
		b.clk.Advance(59 * time.Minute)
		if b.stop(done, syscall.SIGTERM) != ExitOK {
			t.Fatal("unclean stop")
		}
	}
	if eng.count() != 0 {
		t.Errorf("%d tests in a crash loop", eng.count())
	}
}

// askRun asks the daemon for a run with a bare client (no waiting).
func askRun(t *testing.T, b *bed) int64 {
	t.Helper()
	dir, err := b.folder().handles()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(t.Context(), b.clk, ipc.ComponentTarget(dir, b.uid), []ipc.Spec{{Name: runner.VerbRun}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	var a runner.RunAnswer
	if err := cl.Call(t.Context(), runner.VerbRun, struct{}{}, &a); err != nil {
		t.Fatal(err)
	}
	return a.JobID
}

// M04A-R6: nmbd --speedtest-cancel stops the running job, whose row is aborted.
func TestSpeedCancelThroughTheDaemon(t *testing.T) {
	eng := &stubEngine{block: true, start: make(chan struct{}, 1)}
	b := runBed(t, confOneServer, eng, time.Hour)
	done := b.start()
	if id := askRun(t, b); id != 1 {
		t.Fatalf("job %d", id)
	}
	<-eng.start
	var o bytes.Buffer
	code := speedBody(SpeedDepsCLI{Clock: b.clk, Folder: b.folder(), Out: &o, Stderr: &syncBuf{}, Cancel: true})
	if code != ExitOK || o.String() != "{\"state\":\"stopping\",\"stopped\":[1]}\n" {
		t.Fatalf("cancel %d %q", code, o.String())
	}
	b.eventually("the aborted row", func() bool {
		_, rows, _ := runResults(t, b)
		return strings.Contains(rows, `"status":"skipped_busy"`) && strings.Contains(rows, `"reason_code":"cancelled"`)
	})
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// M04A-R2, R4: no server: --speedtest is refused with the reason, and no row is written.
func TestSpeedTestNotConfigured(t *testing.T) {
	b := runBed(t, "[iperf]\nduration = 3\n", &stubEngine{}, time.Hour)
	done := b.start()
	code, out, errOut := runCLI(t, b, false)
	if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "nmbd: "+codeSpeedRefused+": not_configured") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if _, rows, _ := runResults(t, b); rows != "" {
		t.Errorf("rows %q", rows)
	}
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// M04A-R4: without a daemon the client says so and exits 1.
func TestSpeedTestWithoutDaemon(t *testing.T) {
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	code, _, errOut := runCLI(t, b, false)
	if code != ExitFailure || !strings.HasPrefix(errOut, "nmbd: "+codeSpeedUnreachable) {
		t.Fatalf("exit %d err %q", code, errOut)
	}
}

// M04A-R4: --speedtest and --speedtest-cancel are entered with the proof only, as --status: the
// zero proof is refused with the one line and nothing of the run folder is touched.
func TestSpeedTestRefusesTheZeroProof(t *testing.T) {
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	for _, cancel := range []bool{false, true} {
		ops := newRecOps()
		f := b.folder()
		f.Ops = ops
		var out strings.Builder
		errOut := &syncBuf{}
		if code := SpeedTest(sandbox.Proof{}, SpeedDepsCLI{Clock: b.clk, Folder: f, Out: &out, Stderr: errOut, Cancel: cancel}); code != ExitFailure ||
			out.String() != "" || errOut.String() != zeroProofLine {
			t.Fatalf("cancel %v: exit %d, stdout %q, stderr %q", cancel, code, out.String(), errOut.String())
		}
		if len(ops.roots) != 0 || len(ops.names) != 0 {
			t.Fatalf("the client touched the run folder: %v %v", ops.roots, ops.names)
		}
	}
}

// Round 3 B1: the daemon's store takes the kernel's clock-sync state (Deps.ClockSynced): not
// synced, the record says the usage is not known because of the clock.
func TestSpeedUsageWaitsForTheClockSync(t *testing.T) {
	b := runBed(t, confOneServer, &stubEngine{}, time.Hour)
	d := b.deps()
	d.ClockSynced = func() (bool, bool) { return false, true }
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatalf("the daemon did not reach its loop: %v", err)
	}
	b.eventually("the record says the clock", func() bool {
		b.clk.Advance(TickPeriod)
		det := b.record().details()
		return det["usage_unknown_reason"] == "clock_unsynced" && det["usage_period_known"] == false
	})
	if b.stop(done, syscall.SIGTERM) != ExitOK {
		t.Fatal("unclean stop")
	}
}

// FIX-clock (field bug: busybox ntpd never clears STA_UNSYNC): with a daily data limit the
// schedule fails closed while the clock is not synchronised (data_count_failed, no run); the
// same daemon whose clock is synchronised through busybox ntpd's marker knows the usage period
// and runs the scheduled test.
func TestSpeedScheduleRunsOnceTheNTPDMarkerSaysSynced(t *testing.T) {
	for _, marker := range []bool{false, true} {
		b := speedBed(t, 0, true) // the usage on the stick: whole windows once the clock is synced
		dir := filepath.Join(t.TempDir(), "conf")
		mkdirMode(t, dir, 0o755)
		writeFile(t, filepath.Join(dir, speedconf.FileName), confScheduled+"daily_data_limit_mb = 1000\n", 0o644)
		b.speed.Config = func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: dir, Owner: b.uid}) }
		b.speed.Run = RunDeps{Engine: &stubEngine{}, EngineVersion: "t", Dial: noDial, Links: stubLinks{}, FirstDelay: time.Minute, line: lineUp}
		src := clockSources{
			adjtimex: func(tx *syscall.Timex) (int, error) { tx.Status = staUnsync; return 0, nil },
			lstat: func(string) (fs.FileInfo, error) {
				if !marker {
					return nil, fs.ErrNotExist
				}
				return markerInfo{mode: 0o644, mtime: b.clk.Wall().Add(-time.Minute)}, nil
			},
			now: b.clk.Wall, marker: "/m",
		}
		d := b.deps()
		d.ClockSynced = func() (bool, bool) { s, k, _ := src.state(); return s, k }
		done := b.launch(d)
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatalf("the daemon did not reach its loop: %v", err)
		}
		ok := false
		var det map[string]any
		for n := 0; n < 40 && !ok; n++ { // 40 ticks pass the first delay of one minute
			det = b.tick().details()
			if !marker {
				ok = det["speed_sched_last_reason"] == "data_count_failed" && det["speed_sched_runs"] == 0.0 &&
					det["usage_unknown_reason"] == "clock_unsynced"
			} else {
				ok = det["speed_sched_last"] == "ok" && det["speed_sched_runs"] == 1.0 && det["usage_period_known"] == true &&
					det["usage_day_known"] == true && det["usage_unknown_reason"] == nil
			}
		}
		if !ok {
			t.Fatalf("marker %v: the schedule's first outcome: %v", marker, det)
		}
		if b.stop(done, syscall.SIGTERM) != ExitOK {
			t.Fatal("unclean stop")
		}
	}
}
