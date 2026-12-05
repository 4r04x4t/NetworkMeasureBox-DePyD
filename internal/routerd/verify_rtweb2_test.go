package routerd

import (
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
)

// Verifier's tests of package RT-WEB-2 (branch verify/RT-WEB-2 at 9c7b71f; not the
// implementer's), copied in by fix round 2. Each says what it tries to break. The two that
// reproduced a finding and failed on 91eb711 (their names ended in Finding) are checks now:
// their bodies are the verifier's, with the changes named at each.

// Two (here 32) clients save in the same instant: one change is taken, one password check runs,
// and the stored file is that one change, whole.
func TestVerifyManyClientsSaveAtOnce(t *testing.T) {
	b := newActBed(t, actRootConf)
	var accepted, busy, limited, other atomic.Int64
	var wg sync.WaitGroup
	gate, others := make(chan struct{}), make(chan struct{}, 32)
	// the hash takes time on the board: here it lasts until every other client was answered
	// (changed from the verifier's 20 ms sleep: the tests read no real clock)
	slow := func() lite.LoginAnswer {
		b.hashes.Add(1)
		for range 31 {
			<-others
		}
		return lite.LoginAnswer{Result: lite.LoginOK}
	}
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			ans := b.a.Save([]lite.Field{{Name: "duration", Value: strconv.Itoa(6 + i%10)}}, slow)
			if ans.Code != "" {
				others <- struct{}{}
			}
			switch ans.Code {
			case "":
				accepted.Add(1)
			case lite.ActBusy:
				busy.Add(1)
			case lite.ActRateLimited:
				limited.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	close(gate)
	wg.Wait()
	if accepted.Load() != 1 || b.hashes.Load() != 1 || other.Load() != 0 {
		t.Fatalf("accepted %d, hashes %d, busy %d, limited %d, other %d", accepted.Load(), b.hashes.Load(), busy.Load(), limited.Load(), other.Load())
	}
	s := b.read()
	if s.Override.State != speedconf.OverrideApplied || s.Iperf.Duration < 6 || s.Iperf.Duration > 15 {
		t.Fatalf("after the race: %+v duration %d file %q", s.Override, s.Iperf.Duration, b.override())
	}
	if n := strings.Count(b.override(), "\n"); n != 2 {
		t.Errorf("the stored file has %d lines: %q", n, b.override())
	}
}

// Every value the form accepts at its edges is stored, read back by the daemon's own reader and
// effective with the same text; nothing accepted is lost or refused on the way back.
func TestVerifyAcceptedValuesRoundTrip(t *testing.T) {
	b := newActBed(t, actRootConf)
	for i, set := range []map[string]string{
		{"server": "2001:db8::7", "port": "65535", "duration": "15", "streams": "4", "direction": "upload", "schedule": "true", "interval": "10080", "daily_cap": "1e8"},
		{"server": "198.51.100.9", "port": "1", "duration": "3", "streams": "1", "direction": "download", "schedule": "false", "interval": "15", "daily_cap": "0.000001"},
		{"server": netip.AddrFrom16(netip.MustParseAddr("198.51.100.10").As16()).String(), "daily_cap": "0"},
	} {
		b.clk.Advance(settingsGap)
		var pairs []string
		for k, v := range set {
			pairs = append(pairs, k, v)
		}
		before := map[string]string{}
		for _, v := range b.a.table.View(confPtr(b.read())) {
			before[v.Field] = v.Value
		}
		got := savedValues(t, b.save(actPassword, pairs...))
		s := b.read()
		if s.Override.State != speedconf.OverrideApplied {
			t.Fatalf("set %d: the stored file is not applied: %+v, file %q", i, s.Override, b.override())
		}
		for k, v := range set {
			canon, code := b.a.table.Check(k, v)
			// a value equal to the effective one is not stored (webactions.go Save): its source stays
			if code != "" || got[k].Value != canon || (before[k] != canon && got[k].Source != speedconf.SourceWeb) {
				t.Errorf("set %d, %s=%s: canonical %q (%s), effective %+v", i, k, v, canon, code, got[k])
			}
		}
	}
	if s := b.read(); s.Iperf.TargetHost != "198.51.100.10" || s.Speedtest.DailyDataLimitMB != 0 {
		t.Errorf("a mapped address is not stored unmapped, or the cap: %q %v", s.Iperf.TargetHost, s.Speedtest.DailyDataLimitMB)
	}
}

func confPtr(s speedconf.Settings) *speedconf.Settings { return &s }

// Root closes the actions in its file while the daemon runs: the very next request is refused
// (no restart), the stored override stops counting, and "test" lets tests through only.
func TestVerifyRootClosesActionsWithoutRestart(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "9"))
	conf := filepath.Join(b.conf, speedconf.FileName)
	for _, word := range []string{"off", "none", "yes", "", "all,test", "al"} {
		writeFile(t, conf, "[web]\nenabled = true\nactions = "+word+"\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n", 0o644)
		b.clk.Advance(time.Hour)
		for name, ans := range map[string]lite.ActionAnswer{"settings": b.a.Settings(), "save": b.save(actPassword, "port", "5202"),
			"reset": b.a.Reset(b.confirm(actPassword)), "run": b.a.Run(), "stop": b.a.as(1, lite.ActionStop)} { // round 3: of another session, a session's share is 4
			if ans.Code != lite.ActActionsOff {
				t.Errorf("actions = %q, %s: %+v", word, name, ans)
			}
		}
		if s := b.read(); s.Iperf.Duration != 5 || s.Override.State != speedconf.OverrideOff {
			t.Errorf("actions = %q: the override still counts: %d %+v", word, s.Iperf.Duration, s.Override)
		}
	}
	hashes := b.hashes.Load()
	writeFile(t, conf, "[web]\nenabled = true\nactions = test\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n", 0o644)
	b.clk.Advance(time.Hour)
	if ans := b.save(actPassword, "port", "5202"); ans.Code != lite.ActActionsOff {
		t.Errorf("actions = test, save: %+v", ans)
	}
	if ans := b.a.Run(); ans.Code != "" {
		t.Errorf("actions = test, run: %+v", ans)
	}
	if s := b.read(); s.Iperf.Duration != 5 {
		t.Errorf("actions = test: the override counts: %d", s.Iperf.Duration)
	}
	if b.hashes.Load() != hashes {
		t.Errorf("a refused change cost %d hashes", b.hashes.Load()-hashes)
	}
	writeFile(t, conf, "[web]\nenabled = false\nactions = all\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n", 0o644)
	b.run.set(1, "done")
	b.a.tick()
	b.clk.Advance(time.Hour)
	if ans := b.a.Run(); ans.Code != lite.ActActionsOff {
		t.Errorf("enabled = false, run: %+v", ans)
	}
}

// Through the whole daemon with the real login: a stolen cookie cannot guess the password more
// often than a login can (the fourth wrong try is locked, and a right password is locked with
// it), nothing is stored on the way, and after a logout the old cookie opens none of the routes.
func TestVerifyStolenCookieGuessesAreLocked(t *testing.T) {
	b, l, token, done := actionDaemon(t, &stubEngine{}, confWebOn)
	for i := range 3 {
		b.clk.Advance(time.Second)
		if status, _, body := webDo(t, l, webPost("/api/settings/save", token, "password=wrong-password-"+strconv.Itoa(i)+"&duration=9")); status != 401 || !strings.Contains(body, "reauth_failed") {
			t.Fatalf("wrong try %d: %d %s", i, status, body)
		}
	}
	b.clk.Advance(time.Second)
	for _, pw := range []string{"wrong-password-9", secretPassword} {
		status, head, body := webDo(t, l, webPost("/api/settings/save", token, "password="+pw+"&duration=9"))
		if status != 429 || !strings.Contains(head, "Retry-After") {
			t.Fatalf("the fourth try (%d bytes of password): %d %s %s", len(pw), status, head, body)
		}
	}
	if s := b.speed.Config(); s.Iperf.Duration != 3 || s.Override.State != speedconf.OverrideNone {
		t.Fatalf("something was stored: %d %+v", s.Iperf.Duration, s.Override)
	}
	logout := "POST /api/logout HTTP/1.1\r\nHost: 127.0.0.1\r\nOrigin: http://127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + token + "\r\n\r\n"
	if status, _, _ := webDo(t, l, logout); status != 204 {
		t.Fatalf("logout: %d", status)
	}
	get := "GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + token + "\r\n\r\n"
	for name, raw := range map[string]string{"settings": get, "save": webPost("/api/settings/save", token, "password="+secretPassword+"&duration=9"),
		"reset": webPost("/api/settings/reset", token, "password="+secretPassword), "run": webPost("/api/speed/run", token, ""), "stop": webPost("/api/speed/stop", token, "")} {
		if status, _, body := webDo(t, l, raw); status != 401 {
			t.Errorf("%s with a logged-out cookie: %d %s", name, status, body)
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if log := b.out.String(); strings.Contains(log, "web_test_started") || strings.Contains(log, "web_settings_changed") {
		t.Errorf("an action ran: %s", log)
	}
}

// The verifier's finding 3 (R17, memory), now a check: the brief bounds one action at 16 KiB
// allocated on the board. With the daemon's real settings read (the bed's read is the Reader
// nmbd wires) a save, a read of the settings and a start stay under it. Changed from the
// verifier's text: the settings are read once before the first action, as the daemon's start
// does (the first parse of root's file is the start's, not an action's), and the bound is
// heapBound (16 KiB on the 32-bit board, twice that on a 64-bit machine).
func TestVerifyRealAllocationOfOneAction(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector changes what is allocated")
	}
	b := newActBed(t, actRootConf)
	b.read()
	n := 0
	save := allocBytes(func() {
		n++
		b.save(actPassword, "duration", "9", "streams", "2")
	})
	get := allocBytes(func() { b.a.Settings() })
	b.clk.Advance(time.Hour)
	run := allocBytes(func() { b.a.Run() })
	for range 200 {
		b.a.Settings()
	}
	t.Logf("allocated with the real settings read: one save %d B, one GET /api/settings %d B, one start %d B (the bed's fake runner reads no settings; the real one reads them once more)", save, get, run)
	if save > heapBound() {
		t.Errorf("one save allocates %d bytes with the real settings read; the bound is %d", save, heapBound())
	}
	if get > heapBound() || run > heapBound() {
		t.Errorf("one GET /api/settings allocates %d bytes, one start %d", get, run)
	}
}

// The verifier's finding 5 (R6, R15), now a check (unchanged but for its name): a start that
// the runner refuses (no server set, queue full) and a read of the settings are rate limited:
// 200 of each in one instant cost a bounded number of reads of root's file, of the stick and of
// submits to the runner (TestRequestsThatReachTheFilesAreBounded and
// TestRefusedStartsCountInTheLimit hold the exact figures, with the clock advanced).
func TestVerifyRefusedStartsAndReadsAreLimited(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.run.err = runner.ErrNotConfigured
	reads, opens := b.reads.Load(), b.opens.Load()
	for range 200 {
		b.a.Run()
	}
	runReads, runOpens, submits := b.reads.Load()-reads, b.opens.Load()-opens, b.run.submitted()
	reads, opens = b.reads.Load(), b.opens.Load()
	for range 200 {
		b.a.Settings()
	}
	getReads, getOpens := b.reads.Load()-reads, b.opens.Load()-opens
	t.Logf("200 refused starts: %d settings reads, %d stick opens, %d submits; 200 GET /api/settings: %d settings reads, %d stick opens",
		runReads, runOpens, submits, getReads, getOpens)
	if runReads > 12 || submits > 12 {
		t.Errorf("200 refused starts in one instant cost %d settings reads and %d submits to the runner", runReads, submits)
	}
	if getReads > 12 {
		t.Errorf("200 reads of the settings in one instant cost %d reads of root's file and %d of the stick", getReads, getOpens)
	}
}
