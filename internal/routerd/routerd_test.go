package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// B-R06, B-R11: the first start of a boot writes both markers and the two start lines; the
// lines are the contract's keys in its order, UTC, byte for byte.
func TestStartGoldenLinesAndMarkers(t *testing.T) {
	b := newBed(t)
	done := b.start()
	boot := bootOf(1)
	mono := "11231000" // DefaultUptime of the fake clock, in ms
	want := `{"time":"2026-11-20T10:00:00.123Z","level":"info","comp":"nmbd","event":"component_start","msg":"daemon started",` +
		`"values":{"reason":"unknown","starts":1,"unclean":0},"boot":"` + boot + `","mono":` + mono + `,"pid":4242,"seq":1,"clock":"unsynced"}` + "\n" +
		`{"time":"2026-11-20T10:00:00.123Z","level":"info","comp":"nmbd","event":"sandbox_state","msg":"seccomp filter state",` +
		`"values":{"state":"installed"},"boot":"` + boot + `","mono":` + mono + `,"pid":4242,"seq":2,"clock":"unsynced"}` + "\n" +
		`{"time":"2026-11-20T10:00:00.123Z","level":"info","comp":"nmbd","event":"status_listen_ok","msg":"status socket listening",` +
		`"boot":"` + boot + `","mono":` + mono + `,"pid":4242,"seq":3,"clock":"unsynced"}` + "\n"
	if got := b.out.String(); got != want {
		t.Fatalf("start lines:\n got %s\nwant %s", got, want)
	}
	startMs := float64(testStart().UnixMilli())
	wantRun := map[string]any{"format": "nmb-run/1", "boot": boot, "pid": float64(testPid), "started_ts": startMs}
	if got := b.readMarker(runName); !reflect.DeepEqual(got, wantRun) {
		t.Fatalf("run.json %v, want %v", got, wantRun)
	}
	wantStarts := map[string]any{"format": "nmb-starts/1", "boot": boot, "starts": float64(1), "unclean": float64(0),
		"pid": float64(testPid), "started_ts": startMs}
	if got := b.readMarker(startsName); !reflect.DeepEqual(got, wantStarts) {
		t.Fatalf("starts.json %v, want %v", got, wantStarts)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if b.errOut.String() != "" {
		t.Fatalf("stderr %q", b.errOut.String())
	}
}

// B-R05: SIGTERM and SIGINT stop the daemon with exit code 0 within StopBound: the stop takes
// no time on the daemon's clock at all (the fake clock is not moved after the signal, so a stop
// path that waits never returns). The stop line is written and run.json says clean. A closed
// signal channel stops it the same way.
func TestCleanStopWithinBound(t *testing.T) {
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, nil} {
		b := newBed(t)
		done := b.start()
		b.clk.Advance(7 * time.Second)
		var code int
		if sig == nil {
			close(b.stopc)
			code = b.wait(done)
		} else {
			code = b.stop(done, sig)
		}
		if code != ExitOK {
			t.Fatalf("%v: exit %d", sig, code)
		}
		stop := lineOf(t, b.lines(), "component_stop")
		if got := values(t, stop)["uptime_s"]; got != float64(7) {
			t.Errorf("%v: uptime_s %v, want 7", sig, got)
		}
		run := b.readMarker(runName)
		wantStopped := float64(testStart().Add(7 * time.Second).UnixMilli())
		if run["stop"] != "clean" || run["stopped_ts"] != wantStopped || run["started_ts"] != float64(testStart().UnixMilli()) {
			t.Errorf("%v: run.json after the stop: %v", sig, run)
		}
		if b.clk.Pending() != 0 {
			t.Errorf("%v: %d timers left after the stop", sig, b.clk.Pending())
		}
	}
}

// B-R05: SIGHUP is logged and ignored; SIGPIPE is taken without a line (a line into the broken
// pipe would raise it again); another signal is logged as "other". The daemon runs on.
func TestIgnoredSignals(t *testing.T) {
	b := newBed(t)
	done := b.start()
	// SIGPIPE first: a line for it would be the first signal_ignored line, with the code "other".
	for _, sig := range []os.Signal{syscall.SIGPIPE, syscall.SIGPIPE, syscall.SIGHUP, syscall.SIGUSR1} {
		b.sig <- sig
	}
	b.waitCount(`"event":"signal_ignored"`, 2)
	code := b.stop(done, syscall.SIGTERM)
	lines := b.lines()
	want := []string{"component_start", "sandbox_state", "status_listen_ok", "signal_ignored", "signal_ignored", "component_stop"}
	if code != ExitOK || !reflect.DeepEqual(events(lines), want) {
		t.Fatalf("exit %d, events %v, want %v", code, events(lines), want)
	}
	if got := []any{values(t, lines[3])["signal"], values(t, lines[4])["signal"]}; !reflect.DeepEqual(got, []any{"hup", "other"}) {
		t.Fatalf("signal codes %v", got)
	}
}

// B-R05: Signals takes SIGPIPE and SIGHUP on the second channel and SIGTERM, SIGINT and SIGQUIT
// on the stop channel: sent to the process itself they arrive there and do not end it. Without
// the Notify for one of them this test binary dies here (SIGQUIT: with a goroutine dump).
func TestSignalsTakesItsSignals(t *testing.T) {
	stop, other, release := Signals()
	defer release()
	cases := []struct {
		sig syscall.Signal
		ch  <-chan os.Signal
	}{{syscall.SIGPIPE, other}, {syscall.SIGHUP, other}, {syscall.SIGTERM, stop}, {syscall.SIGINT, stop}, {syscall.SIGQUIT, stop}}
	for _, c := range cases {
		if err := syscall.Kill(syscall.Getpid(), c.sig); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-c.ch:
			if got != c.sig {
				t.Fatalf("got %v, want %v", got, c.sig)
			}
		case <-tier.RealDeadline(t, waitLimit/3).Done():
			t.Fatalf("%v did not arrive on its channel", c.sig)
		}
	}
	if len(stop) != 0 || len(other) != 0 {
		t.Fatalf("%d and %d signals left on the channels", len(stop), len(other))
	}
}

// B-R05 (verifier finding 1): no number of other signals can cost a stop signal. Nobody reads
// while SIGHUP and SIGPIPE are sent many times over the room of their channel; the SIGTERM sent
// after them is on the stop channel all the same. With one channel for all of them (room 8)
// it was dropped.
func TestSignalFloodCannotDropTheStop(t *testing.T) {
	stop, other, release := Signals()
	defer release()
	limit := tier.RealDeadline(t, waitLimit).Done()
	// The runtime hands signals over one after the other: wait for each to arrive, so that
	// every one of them really meets the full channel.
	for i := 0; i < 4*otherBuffer; i++ {
		sendUntilSeen(t, other, syscall.SIGHUP, limit)
		sendUntilSeen(t, other, syscall.SIGPIPE, limit)
	}
	if len(other) != otherBuffer {
		t.Fatalf("%d signals wait on the second channel, want it full (%d)", len(other), otherBuffer)
	}
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-stop:
		if got != syscall.SIGTERM {
			t.Fatalf("got %v on the stop channel", got)
		}
	case <-limit:
		t.Fatal("SIGTERM was lost behind a flood of SIGHUP and SIGPIPE")
	}
}

// sendUntilSeen sends the process a signal and, while the channel has room, waits until the
// runtime has put it there.
func sendUntilSeen(t *testing.T, ch <-chan os.Signal, sig syscall.Signal, limit <-chan struct{}) {
	t.Helper()
	before := len(ch)
	if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
	for before < cap(ch) && len(ch) == before {
		select {
		case <-limit:
			t.Fatalf("%v did not arrive", sig)
		default:
			runtime.Gosched()
		}
	}
}

// brokenPipe is a stdout whose reader went away.
type brokenPipe struct{ writes int }

func (p *brokenPipe) Write([]byte) (int, error) {
	p.writes++
	return 0, syscall.EPIPE
}

// B-R05: with stdout closed under the logger the daemon starts, runs, stops cleanly and still
// writes its markers; the failed writes are counted and not repeated.
func TestClosedStdoutDoesNotEndTheDaemon(t *testing.T) {
	b := newBed(t)
	pipe := &brokenPipe{}
	d := b.deps()
	d.Stdout = pipe
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	b.sig <- syscall.SIGPIPE
	b.clk.Advance(3 * TickPeriod)
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if pipe.writes != 4 {
		t.Errorf("%d writes to the closed stdout, want 4 (three start lines, the stop line; none tried again)", pipe.writes)
	}
	if run := b.readMarker(runName); run["stop"] != "clean" {
		t.Errorf("run.json %v", run)
	}
}

// panicClock is a clock whose ticker cannot be made: the daemon body panics after its start.
type panicClock struct {
	clock.Clock
	value any
}

func (p panicClock) NewTicker(time.Duration) clock.Ticker { panic(p.value) }

// B-R07: a panic in the daemon body is one scrubbed panic line and exit code 70; the secret in
// the panic value is not in the output, and the run marker is left without a clean stop.
func TestPanicIsOneScrubbedLineAndExit70(t *testing.T) {
	b := newBed(t)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	b.clock = panicClock{Clock: b.clk, value: "ticker broke, token=" + secret}
	code := b.wait(b.launch(b.deps()))
	lines := b.lines()
	if code != 70 {
		t.Fatalf("exit %d, want 70 (F-04c 3.7.2)", code)
	}
	p := lineOf(t, lines, "panic")
	if p["level"] != "crit" || !strings.HasPrefix(p["err"].(string), "ticker broke") {
		t.Errorf("panic line %v", p)
	}
	if out := b.out.String(); strings.Contains(out, secret) || strings.Contains(out, "a1B2a1B2") {
		t.Errorf("the secret of the panic value is in the output: %s", out)
	}
	if got := events(lines); !reflect.DeepEqual(got, []string{"component_start", "sandbox_state", "status_listen_ok", "panic"}) {
		t.Errorf("events %v", got)
	}
	if run := b.readMarker(runName); run["stop"] != nil {
		t.Errorf("run.json claims a clean stop after a panic: %v", run)
	}
}

// B-R13: every span is on the monotonic clock. The wall clock steps a year forward and two
// back while the daemon runs: no timer fires early, and uptime_s is the monotonic time.
func TestWallClockStepChangesNoSpan(t *testing.T) {
	b := newBed(t)
	done := b.start()
	b.clk.Advance(40 * time.Second)
	b.clk.StepWall(365 * 24 * time.Hour)
	b.clk.Advance(30 * time.Second)
	b.clk.StepWall(-2 * 365 * 24 * time.Hour)
	b.clk.Advance(20 * time.Second)
	if b.clk.Pending() != 1 {
		t.Fatalf("%d timers scheduled, want the one ticker", b.clk.Pending())
	}
	if code := b.stop(done, syscall.SIGINT); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	stop := lineOf(t, b.lines(), "component_stop")
	if got := values(t, stop)["uptime_s"]; got != float64(90) {
		t.Fatalf("uptime_s %v after 90 s of monotonic time and two wall steps, want 90", got)
	}
	if !strings.HasPrefix(stop["time"].(string), "2025-") {
		t.Errorf("the line's time %v does not carry the stepped wall clock", stop["time"])
	}
}

// B-R13: lines carry clock "unsynced" while the kernel says so and when the state cannot be
// read; only a known synchronised clock drops the key.
func TestClockUnsyncedKey(t *testing.T) {
	cases := []struct {
		name   string
		synced func() (bool, bool)
		want   any
	}{
		{"no reader", nil, "unsynced"},
		{"state unknown", func() (bool, bool) { return true, false }, "unsynced"},
		{"not synced", func() (bool, bool) { return false, true }, "unsynced"},
		{"synced", func() (bool, bool) { return true, true }, nil},
	}
	for _, c := range cases {
		b := newBed(t)
		d := b.deps()
		d.ClockSynced = c.synced
		done := b.launch(d)
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatal(err)
		}
		b.stop(done, syscall.SIGTERM)
		for _, l := range b.lines() {
			if l["clock"] != c.want {
				t.Errorf("%s: clock %v in %v, want %v", c.name, l["clock"], l["event"], c.want)
			}
		}
	}
}

// Brief 3.6, honest data, and verifier finding 3: while the boot stamp is unknown the lines and
// the markers carry no boot and no mono, and no count of starts or unclean runs either (never a
// made-up value: "starts 1" on every start of a crash loop was one), the reason is unknown, also
// after a clean stop: an unknown boot is never "the same boot".
func TestUnknownBootIsAbsent(t *testing.T) {
	b := newBed(t)
	b.clk = tclock.New(testStart(), nil, tclock.WithBootUnknown())
	for run := 0; run < 2; run++ {
		if code := b.runOnce(); code != ExitOK {
			t.Fatalf("exit %d", code)
		}
	}
	lines := b.lines()
	starts := 0
	for _, l := range lines {
		if _, ok := l["boot"]; ok || l["mono"] != nil {
			t.Fatalf("line with a boot stamp although none is known: %v", l)
		}
		if l["event"] != "component_start" {
			continue
		}
		starts++
		if got := values(t, l); !reflect.DeepEqual(got, map[string]any{"reason": "unknown"}) {
			t.Errorf("start %d without a boot id: values %v, want the reason only", starts, got)
		}
	}
	if starts != 2 {
		t.Fatalf("%d component_start lines", starts)
	}
	if run := b.readMarker(runName); run["boot"] != nil {
		t.Errorf("run.json %v", run)
	}
	if got := string(readFile(t, filepath.Join(b.dir, startsName))); got != `{"format":"nmb-starts/1"}`+"\n" {
		t.Errorf("starts.json without a boot id: %q, want the format only", got)
	}
}

// The exit codes are the documented ones (docs/cli/nmbd.md; F-04c 3.7.2 for 70).
func TestExitCodes(t *testing.T) {
	if ExitOK != 0 || ExitFailure != 1 || ExitPanic != 70 {
		t.Fatalf("exit codes %d, %d, %d; want 0, 1, 70", ExitOK, ExitFailure, ExitPanic)
	}
}

// B-R09: a missing dependency is refused before anything is opened. (No clock is not one: the
// body then makes the machine's clock on the boot source, as the product does.)
func TestMissingDependencyRefused(t *testing.T) {
	for name, drop := range map[string]func(*Deps){
		"stdout": func(d *Deps) { d.Stdout = nil },
		"stop":   func(d *Deps) { d.Stop = nil },
		"pid":    func(d *Deps) { d.Pid = 0 },
	} {
		b := newBed(t)
		before := b.tree()
		d := b.deps()
		drop(&d)
		if code := runBody(d); code != ExitFailure || b.errOut.String() != "nmbd: internal_error: missing dependency\n" {
			t.Fatalf("no %s: exit %d, stderr %q", name, code, b.errOut.String())
		}
		if !reflect.DeepEqual(b.tree(), before) || b.out.String() != "" {
			t.Fatalf("no %s: something was written", name)
		}
	}
}

// B-R09, B-R10, B-R22: the daemon's folder holds exactly the names of brief 3.4 after a run:
// the two markers, each within its bound and with the marker mode, and the control socket,
// a socket with mode 0660.
func TestOnlyTheTwoMarkers(t *testing.T) {
	b := newBed(t)
	if code := b.runOnce(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		info, err := os.Lstat(filepath.Join(b.dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, e.Name())
		if e.Name() == "ctl.sock" {
			// 0660: the mode of F-04c 3.10.1 as a number, not as the constant under test.
			if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o660 {
				t.Errorf("ctl.sock: mode %v, want a socket with 0660", info.Mode())
			}
			continue
		}
		// 0640 and 1024: the mode and the bound of brief 3.4 as numbers, not as the constants under test.
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o640 || info.Size() > 1024 {
			t.Errorf("%s: mode %v, %d bytes", e.Name(), info.Mode(), info.Size())
		}
	}
	if !reflect.DeepEqual(names, []string{"ctl.sock", runName, startsName}) {
		t.Fatalf("entries %v", names)
	}
}
