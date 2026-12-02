package routerd

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
)

// Package RT-WEB-2: starting and stopping a test from the page, what the loop takes of the
// actions at its tick, and what bounds them (the bed is webactions_test.go's).

// TestWebRunUsesTheRunner (RTWEB2-R1) and TestWebRunRefusals: a start is one job of the web's
// origin, answered 202 with its id; the runner's refusals and a daemon without a runner are
// refusals of the action, and count no test.
func TestWebRunUsesTheRunner(t *testing.T) {
	b := newActBed(t, actRootConf)
	ans := b.a.Run()
	body, ok := ans.Body.(webRunBody)
	if ans.Code != "" || ans.Accepted != lite.ActAccepted || !ok || body.JobID != 1 || body.Queued {
		t.Fatalf("run: %+v", ans)
	}
	if len(b.run.submits) != 1 || b.run.submits[0] != budget.OriginWeb {
		t.Fatalf("submitted %v", b.run.submits)
	}
	m := b.a.members()
	if memberOf(m, "web_tests_started") != int64(1) || memberOf(m, "web_job_id") != int64(1) || memberOf(m, "web_job_state") != "running" {
		t.Errorf("members %+v", m)
	}
}

func TestWebRunRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		code string
	}{"no server": {runner.ErrNotConfigured, lite.ActNotConfigured}, "queue full": {runner.ErrQueueFull, lite.ActQueueFull},
		"stopped": {runner.ErrClosed, lite.ActUnavailable}} {
		b := newActBed(t, actRootConf)
		b.run.err = c.err
		if ans := b.a.Run(); ans.Code != c.code || memberOf(b.a.members(), "web_tests_started") != nil {
			t.Errorf("%s: %+v", name, ans)
		}
		// a start the runner refused counts in the tests' limit like one it took (fix round 2,
		// finding 5): the next one waits testGap, and is then taken
		b.run.err = nil
		if ans := b.a.Run(); ans.Code != lite.ActRateLimited || ans.Retry != testGap || b.run.submitted() != 1 {
			t.Errorf("%s: a start right after a refused one: %+v, %d submits", name, ans, b.run.submitted())
		}
		b.clk.Advance(testGap)
		if ans := b.a.Run(); ans.Code != "" || memberOf(b.a.members(), "web_tests_started") != int64(1) {
			t.Errorf("%s: a start testGap after a refused one: %+v", name, ans)
		}
	}
	b := newActBed(t, actRootConf)
	none := newWebActions(b.clk, b.read, b.file, nil)
	if ans := none.Run(); ans.Code != lite.ActUnavailable {
		t.Errorf("no runner, run: %+v", ans)
	}
	if ans := none.Stop(); ans.Code != lite.ActUnavailable {
		t.Errorf("no runner, stop: %+v", ans)
	}
	b.rootConf(actRootConf + "[web]\nactions = off\n")
	if ans := none.Run(); ans.Code != lite.ActActionsOff {
		t.Errorf("no runner and the actions off, run: %+v (root's switch comes first)", ans)
	}
	b.rootConf(actRootConf)
	// refused requests ask for no record (fix round 3): their count is in the next one
	if lines, _, dirty := none.tick(); len(lines) != 0 || dirty || memberOf(none.members(), "web_action_refused") != int64(3) {
		t.Errorf("tick without a runner: %d lines, dirty %v, members %+v", len(lines), dirty, none.members())
	}
}

// TestTwoWebRunsAtOnceGiveOneJob (RTWEB2-R2, attack 10; KF-0387): two requests in the same
// instant give one job: while the first is being taken by the runner the second is refused, and
// after it the next is "already asked". Python set its busy flag later, in the thread.
func TestTwoWebRunsAtOnceGiveOneJob(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.run.hold, b.run.entered = make(chan struct{}), make(chan struct{}, 1)
	release := sync.OnceFunc(func() { close(b.run.hold) })
	defer release() // a failed test must not leave the first request waiting
	first := make(chan lite.ActionAnswer, 1)
	go func() { first <- b.a.Run() }()
	<-b.run.entered
	for i := range 50 {
		if ans := b.a.Run(); ans.Code != lite.ActBusy {
			t.Fatalf("request %d beside the first: %+v", i, ans)
		}
	}
	release()
	if ans := <-first; ans.Code != "" {
		t.Fatalf("the first: %+v", ans)
	}
	if ans := b.a.Run(); ans.Code != lite.ActAlreadyAsked {
		t.Fatalf("the next: %+v", ans)
	}
	if n := b.run.submitted(); n != 1 {
		t.Fatalf("%d jobs", n)
	}
}

// TestStopOnlyThePagesJobs (RTWEB2-D5, attack 10): a stop names the ids the page started (the
// last four) and never 0: a scheduled job or one started over ssh is not cancelled.
func TestStopOnlyThePagesJobs(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.run.set(100, "running") // a scheduled job
	b.run.next = 100
	if ans := b.a.Stop(); ans.Code != "" || len(ans.Body.(stopBody).Stopped) != 0 || len(b.run.stops) != 0 {
		t.Fatalf("a stop before the page started a test: %+v, runner got %v", ans, b.run.stops)
	}
	b.clk.Advance(stopGap)
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatal(ans)
	}
	ans := b.a.Stop()
	if got := ans.Body.(stopBody).Stopped; len(got) != 1 || got[0] != 101 {
		t.Fatalf("stopped %v", got)
	}
	for _, id := range b.run.stops {
		if id == 0 || id == 100 {
			t.Fatalf("the runner was asked to stop %d", id)
		}
	}
	if s, _ := b.run.Job(100); s.State != "running" {
		t.Errorf("the scheduled job: %s", s.State)
	}
}

// TestWebJobPublishesEveryTick (RTWEB2-R3, brief D6): while a test of the page is not done every
// tick asks for a publish (the record is then published at each tick, not every third); its end
// asks for one more; after that none.
func TestWebJobPublishesEveryTick(t *testing.T) {
	b := newActBed(t, actRootConf)
	if _, _, dirty := b.a.tick(); dirty {
		t.Fatal("dirty before anything happened")
	}
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatal(ans)
	}
	b.run.set(1, "queued")
	for i, want := range []string{"queued", "queued", "running", "running"} {
		if i == 2 {
			b.run.set(1, "running")
		}
		_, _, dirty := b.a.tick()
		if got := memberOf(b.a.members(), "web_job_state"); !dirty || got != want {
			t.Fatalf("tick %d: dirty %v, state %v", i, dirty, got)
		}
	}
	b.run.set(1, "done")
	if _, _, dirty := b.a.tick(); !dirty || memberOf(b.a.members(), "web_job_state") != "done" {
		t.Fatal("the end is not published")
	}
	for i := range 3 {
		if _, _, dirty := b.a.tick(); dirty {
			t.Fatalf("tick %d after the end asks for a publish", i)
		}
	}
}

// TestAuditLineHasNoSecret (RTWEB2-R13, attack 12): one line per accepted change and per started
// or stopped test, with the names of the changed keys and the values of the keys that are not
// personal; never the server's address, the password or a refusal.
func TestAuditLineHasNoSecret(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "server", actServer, "port", "5202", "duration", "5"))
	b.save("wrong-password-1", "port", "1")
	b.clk.Advance(settingsGap)
	b.save("wrong-password-2", "port", "5203")
	b.a.Reset(b.confirm(actPassword))
	b.a.Run()
	b.a.Stop()
	lines, dropped, _ := b.a.tick()
	var events []string
	text := ""
	for _, l := range lines {
		events = append(events, l.event)
		text += l.event + " " + l.msg
		for _, v := range l.values {
			text += " " + v.k + "=" + stringOf(v.v)
		}
	}
	if got := strings.Join(events, ","); got != "web_settings_changed,web_settings_reset,web_test_started,web_test_stopped" || dropped != 0 {
		t.Fatalf("events %s, dropped %d", got, dropped)
	}
	if !strings.Contains(text, "keys=server,port") || !strings.Contains(text, "port=5202") || strings.Contains(text, "duration=") {
		t.Errorf("the change's line: %s", text)
	}
	members := ""
	for _, m := range b.a.members() {
		members += m.Name + "=" + stringOf(m.Value) + " "
	}
	for _, secret := range []string{actServer, actPassword, "wrong-password", "192.0.2", "5203"} {
		if strings.Contains(text, secret) || strings.Contains(members, secret) {
			t.Errorf("%q is in a line or a member: %s | %s", secret, text, members)
		}
	}
}

func stringOf(v any) string { return fmt.Sprint(v) }

// TestAuditQueueIsBounded (RTWEB2-R13): without a tick the queue keeps auditQueue lines and
// counts the rest.
func TestAuditQueueIsBounded(t *testing.T) {
	b := newActBed(t, actRootConf)
	for i := range 20 {
		b.clk.Advance(time.Hour)
		if ans := b.save(actPassword, "duration", string(rune('3'+i%7))); ans.Code != "" {
			t.Fatalf("change %d: %+v", i, ans)
		}
	}
	lines, dropped, dirty := b.a.tick()
	if len(lines) != auditQueue || dropped != 20-auditQueue || !dirty {
		t.Fatalf("%d lines, %d dropped", len(lines), dropped)
	}
	if lines, dropped, _ := b.a.tick(); len(lines) != 0 || dropped != 0 {
		t.Errorf("a second tick: %d lines, %d dropped", len(lines), dropped)
	}
}

// TestHungStickHoldsOneConnection (RTWEB2-R15) and TestActionsNeverWaitForTheLoop: a stick that
// hangs holds the one action that reached it; every other action is refused at once (so at most
// one web goroutine waits on the stick), and the loop's share (tick, members) is not held up.
// No loop runs in any of these tests: every action answered without one.
func TestHungStickHoldsOneConnection(t *testing.T) {
	b := newActBed(t, actRootConf)
	inner, hung, release := b.file.Stick, make(chan struct{}, 4), make(chan struct{})
	var hang atomic.Bool
	b.file.Stick = func() (*statefile.Dir, error) {
		if hang.Load() {
			hung <- struct{}{}
			<-release
		}
		return inner()
	}
	// the stick is first touched by the settings read of the action (the override), then by its write
	b.reader = speedconf.NewReader(speedconf.Source{Folder: b.conf, Owner: ownUID()}, b.file.Overlay())
	b.a = newWebActions(b.clk, b.read, b.file, b.run)
	hang.Store(true)
	first := make(chan lite.ActionAnswer, 1)
	go func() { first <- b.save(actPassword, "duration", "7") }()
	<-hung
	for i := range 50 {
		for name, ans := range map[string]lite.ActionAnswer{"settings": b.a.Settings(), "save": b.save(actPassword, "port", "5202"),
			"reset": b.a.Reset(b.confirm(actPassword)), "run": b.a.Run(), "stop": b.a.Stop()} {
			if ans.Code != lite.ActBusy || ans.Retry <= 0 {
				t.Fatalf("%s beside a hung action (round %d): %+v", name, i, ans)
			}
		}
		b.a.tick()
		b.a.members()
	}
	if len(hung) != 0 || b.hashes.Load() != 0 {
		t.Fatalf("a second goroutine reached the stick, or a hash ran: %d %d", len(hung), b.hashes.Load())
	}
	hang.Store(false)
	close(release)
	if ans := <-first; ans.Code != "" {
		t.Fatalf("the held action: %+v", ans)
	}
	if ans := b.a.Run(); ans.Code != "" {
		t.Errorf("an action after the stick answered: %+v", ans)
	}
}

func TestActionsNeverWaitForTheLoop(t *testing.T) {
	src := string(readFile(t, "webactions.go")) + string(readFile(t, "websettings.go"))
	for _, bad := range []string{"dm.", "*daemon", ".emit(", "status.pub", "<-"} {
		if strings.Contains(src, bad) {
			t.Errorf("webactions.go names %s: an action must not reach the loop or wait on a channel", bad)
		}
	}
}

// actionHeapBound is the most one action may allocate on the board (brief RT-WEB-2 section 5,
// R17), on the real path: the daemon's own Reader on root's file and the stick's folder, the
// action, the stored file's write. Section 5 has the figures measured on linux/mips under
// qemu-mips (2026-12-02): the largest is a save that writes. On a 64-bit machine the same
// values take up to twice the room (the gate runs these tests there too).
const actionHeapBound = 16 << 10

func heapBound() uint64 { return actionHeapBound * (strconv.IntSize / 32) }

// TestSaveHeapBound (RTWEB2-R17; fix round 2, finding 3): what each action allocates with the
// daemon's real settings read (the Reader nmbd wires, on real files: nothing is replaced by a
// constant) stays under actionHeapBound: a read of the settings, a save that writes, a reset, a
// start and a stop. The runner's own read at a start is the same Reader's (measured here as a
// second read). A change of root's file is not an action: its one parse is the reader's
// (speedconf TestReaderParsesOnlyWhatChanged).
func TestSaveHeapBound(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector changes what is allocated")
	}
	b := newActBed(t, actRootConf)
	n := 0
	measure := func(name string, do func() lite.ActionAnswer) {
		t.Helper()
		const runs = 8
		var total uint64
		for range runs + 1 {
			b.run.set(b.run.next, "done")
			b.a.tick()
			b.clk.Advance(time.Hour)
			n++
			var ans lite.ActionAnswer
			got := allocBytes(func() { ans = do() })
			if ans.Code != "" || ans.Login != nil {
				t.Fatalf("%s: %+v", name, ans)
			}
			if n > 1 { // the first action of all warms up (the reader's first parse)
				total += got
			}
		}
		per := total / runs
		t.Logf("%s on %s: %d bytes allocated per action", name, runtime.GOARCH, per)
		if per > heapBound() {
			t.Errorf("%s allocates %d bytes, the bound is %d", name, per, heapBound())
		}
	}
	measure("GET /api/settings", b.a.Settings)
	measure("a save that writes", func() lite.ActionAnswer {
		return b.save(actPassword, "duration", string(rune('3'+n%7)), "streams", string(rune('1'+n%4)), "server", actServer)
	})
	measure("a save of the effective values", func() lite.ActionAnswer { return b.save(actPassword, "port", "5201") })
	measure("a reset", func() lite.ActionAnswer { return b.a.Reset(b.confirm(actPassword)) })
	measure("a start (with the runner's own settings read)", func() lite.ActionAnswer { b.read(); return b.a.Run() })
	measure("a stop", b.a.Stop)
}

// TestSavedSettingsReachTheSchedule (RTWEB2-R8; KF-0242): a saved value is what the runner's
// next read gives, with no restart: the daemon's one settings read is the merged one, and a
// reset gives root's value back.
func TestSavedSettingsReachTheSchedule(t *testing.T) {
	b := newActBed(t, actRootConf+"automated_enabled = false\n[speedtest]\niperf3_interval_min = 120\n")
	if s := b.read(); s.Speedtest.Iperf3IntervalMin != 120 || s.Iperf.AutomatedEnabled || s.Iperf.Duration != 5 {
		t.Fatalf("before: %+v", s.Speedtest)
	}
	sum := b.read().Sum
	savedValues(t, b.save(actPassword, "interval", "30", "schedule", "true", "duration", "9", "daily_cap", "250"))
	s := b.read()
	if s.Speedtest.Iperf3IntervalMin != 30 || !s.Iperf.AutomatedEnabled || s.Iperf.Duration != 9 || s.Speedtest.DailyDataLimitMB != 250 || s.Sum == sum {
		t.Fatalf("after the save: %+v %+v", s.Speedtest, s.Iperf)
	}
	if s.Override.State != speedconf.OverrideApplied || s.Iperf.TargetHost != "192.0.2.10" {
		t.Errorf("override %+v", s.Override)
	}
	b.clk.Advance(settingsGap)
	savedValues(t, b.a.Reset(b.confirm(actPassword)))
	if s := b.read(); s.Speedtest.Iperf3IntervalMin != 120 || s.Iperf.AutomatedEnabled || s.Sum != mixNone(sum, s) {
		t.Errorf("after the reset: %+v", s.Speedtest)
	}
}

// mixNone: the sum of a read is the same for the same files (the read before the save had no
// override either).
func mixNone(sum uint64, s speedconf.Settings) uint64 {
	if s.Override.State == speedconf.OverrideNone {
		return sum
	}
	return 0
}

// allocBytes is what fn allocates, in bytes (this goroutine's, with the collector held off).
func allocBytes(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestNoWriteBelowEtc (RTWEB2-R10, source test): the actions name no path at all: the one place
// they write is the folder WebSettings.Stick opens, through statefile's handle, and the file's
// name is speedconf's.
func TestNoWriteBelowEtc(t *testing.T) {
	src := string(readFile(t, "webactions.go")) + string(readFile(t, "websettings.go"))
	for _, bad := range []string{`"/`, `"os"`, "nmb.conf", "FileName", "OpenRoot", "syscall"} {
		if strings.Contains(src, bad) {
			t.Errorf("webactions.go names %s", bad)
		}
	}
	for call, want := range map[string]int{".WriteAtomic(": 1, ".Remove(": 1, "w.Stick()": 1} {
		if n := strings.Count(src, call); n != want {
			t.Errorf("webactions.go and websettings.go: %d times %s, reviewed %d", n, call, want)
		}
	}
	if strings.Contains(speedconf.OverrideFile, "nmb.conf") || speedconf.OverrideFile != "web-settings.conf" {
		t.Errorf("the override's name %q", speedconf.OverrideFile)
	}
}
