package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/web/lite"
)

// Package RT-WEB-2, fix round 2: one test for each finding of the verifier that had none (the
// bed is webactions_test.go's; the settings are read through the daemon's own Reader).

// TestResetNeedsPassword (RTWEB2-R9; finding 4): a reset with a wrong password is refused with
// the login's answer on the daemon's side: the stored settings stay, nothing is counted as a
// change and no line is queued; the check ran once. With the right password the file is gone.
func TestResetNeedsPassword(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "7"))
	b.a.tick()
	stored, hashes := b.override(), b.hashes.Load()
	b.clk.Advance(settingsGap)
	for _, pw := range []string{"wrong-password-1", ""} {
		ans := b.a.Reset(b.confirm(pw))
		if ans.Login == nil || ans.Login.Result != lite.LoginFailed || ans.Code != "" || ans.Body != nil {
			t.Fatalf("a reset with the password %q: %+v", pw, ans)
		}
	}
	lines, _, _ := b.a.tick()
	s := b.read()
	got := []any{b.override(), b.hashes.Load() - hashes, len(lines), memberOf(b.a.members(), "web_settings_changes"), s.Iperf.Duration, s.Override.State}
	if want := []any{stored, int64(2), 0, int64(1), int64(7), speedconf.OverrideApplied}; !reflect.DeepEqual(got, want) || stored == "" {
		t.Fatalf("after two refused resets: file, checks, lines, changes, duration, override:\n%v, want\n%v", got, want)
	}
	// a refused reset does not count in the settings' limit: the owner's right one is taken at once
	if v := savedValues(t, b.a.Reset(b.confirm(actPassword))); v["duration"].Value != "5" || b.override() != "" {
		t.Fatalf("a reset with the right password: %+v, file %q", v, b.override())
	}
	if lines, _, _ := b.a.tick(); len(lines) != 1 || lines[0].event != "web_settings_reset" {
		t.Errorf("the reset's line: %+v", lines)
	}
}

// TestResetWithWrongPasswordThroughTheDaemon (RTWEB2-R9; finding 4, attack 3): the same through
// the web server, the real login and the daemon: 401 reauth_failed, the override still applied,
// the failure counted as a failed login; the right password removes it.
func TestResetWithWrongPasswordThroughTheDaemon(t *testing.T) {
	b, l, token, done := actionDaemon(t, &stubEngine{}, confWebOn)
	b.clk.Advance(time.Second) // past the spacing of hashes
	if status, _, body := webDo(t, l, webPost("/api/settings/save", token, "password="+secretPassword+"&duration=9")); status != 200 {
		t.Fatalf("save: %d %s", status, body)
	}
	b.clk.Advance(settingsGap)
	status, head, body := webDo(t, l, webPost("/api/settings/reset", token, "password=wrong-password-1"))
	if status != 401 || !strings.Contains(body, `"reauth_failed"`) || strings.Contains(head, "Set-Cookie") {
		t.Fatalf("a reset with a wrong password: %d %s %s", status, head, body)
	}
	if s := b.speed.Config(); s.Iperf.Duration != 9 || s.Override.State != speedconf.OverrideApplied {
		t.Fatalf("after the refused reset: %d %+v", s.Iperf.Duration, s.Override)
	}
	hasAll(t, "record", b.recordWith(`"web_login_failed":1`), `"web_settings":"applied"`, `"web_settings_changes":1`)
	b.clk.Advance(time.Second)
	if status, _, body = webDo(t, l, webPost("/api/settings/reset", token, "password="+secretPassword)); status != 200 || !strings.Contains(body, `"web_settings":"none"`) {
		t.Fatalf("a reset with the right password: %d %s", status, body)
	}
	if s := b.speed.Config(); s.Iperf.Duration != 3 || s.Override.State != speedconf.OverrideNone {
		t.Fatalf("after the reset: %d %+v", s.Iperf.Duration, s.Override)
	}
	b.tick() // the loop writes the actions' lines at its tick
	b.waitCount(`"event":"web_settings_reset"`, 1)
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	hasNone(t, b.out.String(), secretPassword, "wrong-password-1", token)
}

// TestRequestsThatReachTheFilesAreBounded (RTWEB2-R6, R15; finding 5): however many requests a
// session sends, at most askMost in askWindow reach root's file and the stick, a read of the
// settings like every other action; the others are refused before any file is looked at, with
// the wait. On the daemon's clock: a new window lets the next askMost through.
func TestRequestsThatReachTheFilesAreBounded(t *testing.T) {
	b := newActBed(t, actRootConf)
	all, none := [3]int64{askMost, askMost, askMost}, [3]int64{}
	if got := floodSettings(t, b, 200); got != all {
		t.Fatalf("200 reads of the settings in one instant: %v settings reads, stick opens and answers; want %v", got, all)
	}
	b.clk.Advance(askWindow - time.Nanosecond)
	if got := floodSettings(t, b, 200); got != none {
		t.Fatalf("200 more just before the window's end: %v settings reads, stick opens and answers", got)
	}
	b.clk.Advance(time.Nanosecond)
	if got := floodSettings(t, b, 200); got != all {
		t.Fatalf("200 more in the next window: %v settings reads, stick opens and answers", got)
	}
	// one request a second for an hour: askMost in every askWindow, never more
	b.clk.Advance(askWindow)
	most := int64(time.Hour/askWindow) * askMost
	if got := hourOfRequests(b, func() { b.a.Settings() }); got > most || got < most-askMost {
		t.Fatalf("one request a second for an hour: %d settings reads, want at most %d", got, most)
	}
	if n, _ := memberOf(b.a.members(), "web_action_refused").(int64); n < 500 {
		t.Errorf("the refused requests are not counted: %v", n)
	}
}

// floodSettings asks for the settings n times in one instant: how many read the settings, opened
// the stick and were answered; every other one must be refused with a wait inside the window.
func floodSettings(t *testing.T, b *actBed, n int) [3]int64 {
	t.Helper()
	reads, opens, taken := b.reads.Load(), b.opens.Load(), int64(0)
	for i := range n {
		ans := b.a.Settings()
		if ans.Code == "" {
			taken++
			continue
		}
		if ans.Code != lite.ActRateLimited || ans.Retry <= 0 || ans.Retry > askWindow {
			t.Fatalf("read %d: %+v", i, ans)
		}
	}
	return [3]int64{b.reads.Load() - reads, b.opens.Load() - opens, taken}
}

// hourOfRequests does one request a second for an hour of the bed's clock: the settings reads.
func hourOfRequests(b *actBed, do func()) int64 {
	reads := b.reads.Load()
	for range int(time.Hour / time.Second) {
		do()
		b.clk.Advance(time.Second)
	}
	return b.reads.Load() - reads
}

// TestRefusedStartsCountInTheLimit (RTWEB2-R6; finding 5): a start the runner refuses (no server
// set, the queue full, the runner stopped) counts in the tests' limit like one it takes: 200 in
// one instant give one submit, and an hour of one request a second gives testsPerHour, with the
// settings reads bounded by the limit of all requests.
func TestRefusedStartsCountInTheLimit(t *testing.T) {
	for name, err := range map[string]error{"no server": runner.ErrNotConfigured, "queue full": runner.ErrQueueFull, "stopped": runner.ErrClosed} {
		b := newActBed(t, actRootConf)
		b.run.err = err
		reads, opens := b.reads.Load(), b.opens.Load()
		for range 200 {
			if ans := b.a.Run(); ans.Code == "" {
				t.Fatalf("%s: a start was taken: %+v", name, ans)
			}
		}
		if got := [3]int64{int64(b.run.submitted()), b.reads.Load() - reads, b.opens.Load() - opens}; got != [3]int64{1, askMost, askMost} {
			t.Fatalf("%s: 200 starts in one instant: %v submits, settings reads and stick opens", name, got)
		}
		b.clk.Advance(time.Hour)
		got, most := hourOfRequests(b, func() { b.a.Run() }), int64(time.Hour/askWindow)*askMost
		if n := b.run.submitted() - 1; n != testsPerHour || got > most {
			t.Errorf("%s: an hour of one start a second: %d submits (want %d), %d settings reads (at most %d)", name, n, testsPerHour, got, most)
		}
		if memberOf(b.a.members(), "web_tests_started") != nil {
			t.Errorf("%s: a refused start is counted as a started test: %+v", name, b.a.members())
		}
	}
}

// TestGapCountsFromTheEndOfATest (RTWEB2-R6, brief D8; finding 6): the 60 s after a test count
// from its end, not from its start: the clock runs on for ten minutes while the page's test
// runs, and the next start is refused until testGap after the tick that saw it done.
func TestGapCountsFromTheEndOfATest(t *testing.T) {
	b := newActBed(t, actRootConf)
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatalf("run: %+v", ans)
	}
	b.clk.Advance(10 * time.Minute)
	if ans := b.a.Run(); ans.Code != lite.ActAlreadyAsked {
		t.Fatalf("a start while the page's test still runs, ten minutes on: %+v", ans)
	}
	b.run.set(1, "done")
	if _, _, dirty := b.a.tick(); !dirty {
		t.Error("the end of the page's test does not publish the record")
	}
	b.clk.Advance(testGap - time.Second)
	if ans := b.a.Run(); ans.Code != lite.ActRateLimited || ans.Retry != time.Second {
		t.Fatalf("a start one second before testGap after the end: %+v", ans)
	}
	if n := b.run.submitted(); n != 1 {
		t.Fatalf("%d submits", n)
	}
	b.clk.Advance(time.Second)
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatalf("a start testGap after the end: %+v", ans)
	}
}

// TestActionsOffComesBeforeEveryLimit (brief D8; finding 8): root's switch is checked before the
// action's own limit: while a test of the page runs and right after a change, with the actions
// closed every action answers actions_off, never already_asked or rate_limited; with actions =
// test a change is actions_off, never rate_limited.
func TestActionsOffComesBeforeEveryLimit(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "7"))
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatalf("run: %+v", ans)
	}
	// now a start would be "already asked" and a change "rate limited" (TestActionRateLimits)
	hashes := b.hashes.Load()
	b.rootConf(actRootConf + "[web]\nactions = off\n")
	for name, ans := range map[string]lite.ActionAnswer{"run": b.a.Run(), "stop": b.a.Stop(), "save": b.save(actPassword, "duration", "9"),
		"reset": b.a.Reset(b.confirm(actPassword))} {
		if ans.Code != lite.ActActionsOff || ans.Retry != 0 {
			t.Errorf("actions = off, %s inside its own limit: %+v", name, ans)
		}
	}
	b.rootConf(actRootConf + "[web]\nactions = test\n")
	for name, ans := range map[string]lite.ActionAnswer{"save": b.save(actPassword, "duration", "9"), "reset": b.a.Reset(b.confirm(actPassword))} {
		if ans.Code != lite.ActActionsOff {
			t.Errorf("actions = test, %s inside the settings' limit: %+v", name, ans)
		}
	}
	if b.hashes.Load() != hashes || b.run.submitted() != 1 {
		t.Errorf("a refused action cost %d password checks, %d submits", b.hashes.Load()-hashes, b.run.submitted())
	}
}

// TestSaveOfEffectiveValues (brief D3; finding 10): a value equal to the effective one is no
// change: it is not stored and its source stays, so root's later edit of that key still counts.
// A save of such values alone writes nothing and queues no line, and it counts in the settings'
// limit like a save that wrote, because its password was checked.
func TestSaveOfEffectiveValues(t *testing.T) {
	b := newActBed(t, actRootConf)
	v := savedValues(t, b.save(actPassword, "duration", "5", "port", "5201"))
	if got := []any{v["duration"].Source, v["port"].Source, b.override(), b.hashes.Load()}; !reflect.DeepEqual(got, []any{speedconf.SourceFile, speedconf.SourceDefault, "", int64(1)}) {
		t.Fatalf("a save of the effective values: sources, file, checks: %v", got)
	}
	if lines, _, _ := b.a.tick(); len(lines) != 0 || memberOf(b.a.members(), "web_settings_changes") != nil {
		t.Errorf("a save that changed nothing: %d lines, members %+v", len(lines), b.a.members())
	}
	if ans := b.save(actPassword, "duration", "9"); ans.Code != lite.ActRateLimited || ans.Retry != settingsGap || b.hashes.Load() != 1 {
		t.Fatalf("a change right after a save that changed nothing: %+v (it must count in the limit), %d checks", ans, b.hashes.Load())
	}
}

// TestSaveStoresOnlyWhatDiffers (brief D3; finding 10): of one new value and one that is the
// effective one only the first is stored; root's later edit of the key that was not stored
// counts, and the web's own value sent again does not write the file again.
func TestSaveStoresOnlyWhatDiffers(t *testing.T) {
	b := newActBed(t, actRootConf)
	v := savedValues(t, b.save(actPassword, "duration", "9", "port", "5201"))
	if got := []any{v["duration"].Source, v["port"].Source, b.override()}; !reflect.DeepEqual(got, []any{speedconf.SourceWeb, speedconf.SourceDefault, "[iperf]\nduration = 9\n"}) {
		t.Fatalf("a save of one new value and one effective one: sources, file: %v", got)
	}
	b.rootConf(actRootConf + "target_port = 5300\n")
	if s := b.read(); s.Iperf.TargetPort != 5300 || s.Iperf.Duration != 9 {
		t.Errorf("after root's edit: port %d duration %d", s.Iperf.TargetPort, s.Iperf.Duration)
	}
	b.clk.Advance(settingsGap)
	path := filepath.Join(b.stick, speedconf.OverrideFile)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	savedValues(t, b.save(actPassword, "duration", "9"))
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Errorf("the override was written again for a value it holds (%v)", err)
	}
}

// TestBadActionsWordIsLoggedOncePerChange (brief D1; finding 11): a [web] actions word that is
// not off, test or all is one warning line at the start and one for each later change of root's
// file that has such a word, however often the file is read; never one per request. (The
// logger's own rule folds the same line within repeatWindow into a count, so the edits here are
// that far apart.)
func TestBadActionsWordIsLoggedOncePerChange(t *testing.T) {
	const line = `"event":"web_actions_invalid"`
	b, l, token, done, conf := actionDaemonAt(t, &stubEngine{}, confWebOn+"actions = sometimes\n")
	get := "GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + token + "\r\n\r\n"
	ask := func(want int) {
		t.Helper()
		for range 3 {
			if status, _, body := webDo(t, l, get); status != want {
				t.Fatalf("settings: %d %s, want %d", status, body, want)
			}
			b.tick()
		}
	}
	ask(403)
	b.waitCount(line, 1)
	for i, edit := range []struct {
		text  string
		lines int
		want  int
	}{
		{confWebOn + "actions = sometimes\n# a comment\n", 2, 403}, // the file changed, the word is still bad
		{confWebOn + "actions = all\n", 2, 200},                    // a good word: no line
		{confWebOn + "actions = maybe\n", 3, 403},                  // bad again
		{confWebOn + "actions = never\n", 4, 403},                  // the same size within the same second: another bad word
	} {
		writeFile(t, conf, edit.text, 0o644)
		b.clk.Advance(repeatWindow)
		ask(edit.want)
		b.waitCount(line, edit.lines)
		if got, _ := b.out.count(line); got != edit.lines {
			t.Fatalf("edit %d: %d lines, want %d: %s", i, got, edit.lines, b.out.String())
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if got := strings.Count(b.out.String(), line); got != 4 {
		t.Errorf("%d lines at the end, want 4", got)
	}
}
