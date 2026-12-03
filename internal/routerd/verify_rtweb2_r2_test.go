package routerd

import (
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
)

// Verifier's tests of fix round 2 of package RT-WEB-2 (branch verify/RT-WEB-2 at 345e883; not the
// implementer's), copied in by fix round 3. The one that reproduced a finding and failed on
// b74598c is a check now; what round 3 changed in the verifier's text is named at each test.

// Requests without a session, with a foreign Origin or with the wrong method never count in the
// limit of all requests: after 60 of them the owner's first request is served.
func TestVerifyR2UnauthenticatedRequestsDoNotUseTheLimit(t *testing.T) {
	b, l, token, done := actionDaemon(t, &stubEngine{}, confWebOn)
	get := func(tok string) string {
		return "GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + tok + "\r\n\r\n"
	}
	none := strings.Repeat("0", 64)
	foreign := strings.Replace(webPost("/api/speed/run", token, ""), "Origin: http://127.0.0.1", "Origin: http://192.0.2.9", 1)
	for i := range 20 {
		for name, c := range map[string]struct {
			raw  string
			want int
		}{"no cookie": {"GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", 401}, "a cookie that is no session": {get(none), 401},
			"run without a session": {webPost("/api/speed/run", none, ""), 401}, "foreign origin with the session": {foreign, 403},
			"GET on run with the session": {strings.Replace(get(token), "/api/settings", "/api/speed/run", 1), 405}} {
			if status, _, body := webDo(t, l, c.raw); status != c.want {
				t.Fatalf("round %d, %s: %d %s", i, name, status, body)
			}
		}
	}
	if status, _, body := webDo(t, l, get(token)); status != 200 {
		t.Fatalf("the owner's first request after 100 refused ones: %d %s", status, body)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The verifier's finding R2-2, now a check: the limit of the requests was the page's, and whoever
// held one cookie and asked often enough took every place of every window. A session has its
// own share now: beside a cookie that asks 20 times a second for ten minutes the owner's session
// is served exactly as it is served alone, whichever of the two requests of a step comes first.
// Changed from the verifier's text: the two askers are two sessions (the verifier's bed had
// none), the run without the other cookie is added, and the check is "as when alone" (the owner
// asks once a second, its own share is askMost in askWindow).
func TestVerifyR2OneCookieDoesNotHoldEveryPlace(t *testing.T) {
	const owner, other = 11, 22
	// steps of 50 ms for ten minutes; the cookie holder asks once at every step, the owner once a
	// second. ownerFirst: in the owner's step the owner's request arrives before the other one.
	try := func(flood, ownerFirst bool) (served, refused int) {
		b := newActBed(t, actRootConf)
		ask := func() {
			if b.a.as(owner, lite.ActionSettings).Code == "" {
				served++
			} else {
				refused++
			}
		}
		for step := range 12000 {
			b.clk.Advance(50 * time.Millisecond)
			mine := step%20 == 7
			if mine && ownerFirst {
				ask()
			}
			if flood {
				b.a.as(other, lite.ActionSettings) // the cookie holder
			}
			if mine && !ownerFirst {
				ask()
			}
		}
		return served, refused
	}
	alone, _ := try(false, true)
	after, afterNo := try(true, false)
	before, beforeNo := try(true, true)
	t.Logf("ten minutes, the owner asking once a second: served %d alone; beside one cookie that asks 20 times a second served %d and refused %d when "+
		"the owner's request arrives after the other one of its step, served %d and refused %d when it arrives first", alone, after, afterNo, before, beforeNo)
	if want := 10 * 60 * askMost / int(askWindow/time.Second); alone != want || after != alone || before != alone {
		t.Errorf("the owner's session is served %d times alone, %d and %d times beside the other cookie; want %d each", alone, after, before, want)
	}
}

// The 60 s hold and the hourly count after starts the runner refuses, as the brief now says (D8).
func TestVerifyR2RefusedStartHoldsTheNext(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.run.err = runner.ErrNotConfigured
	if ans := b.a.Run(); ans.Code != lite.ActNotConfigured {
		t.Fatalf("a start without a server: %+v", ans)
	}
	b.run.err = nil
	b.clk.Advance(testGap - time.Second)
	if ans := b.a.Run(); ans.Code != lite.ActRateLimited || ans.Retry != time.Second {
		t.Fatalf("a start 59 s after a refused one: %+v", ans)
	}
	b.clk.Advance(time.Second)
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatalf("a start 60 s after a refused one: %+v", ans)
	}
	if n := b.run.submitted(); n != 2 {
		t.Fatalf("%d submits", n)
	}
}

// The order of the checks: busy and the limit of all requests come before root's switch (they
// cost no file), root's switch before every limit of an action. (Changed in round 3: the five
// requests with the actions closed come from another session, since one session's share is 4
// now, and the 20 over the limit come after that session's share is used up.)
func TestVerifyR2OrderOfTheChecks(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "9"))
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatal(ans)
	}
	b.a.Stop()
	conf := filepath.Join(b.conf, speedconf.FileName)
	writeFile(t, conf, "[web]\nenabled = true\nactions = off\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n", 0o644)
	// every own limit is taken now (a change, a running test, a stop): root's switch still answers first
	for name, ans := range map[string]lite.ActionAnswer{"save": b.saveAs(1, actPassword, "port", "5202"), "reset": b.resetAs(1, actPassword),
		"run": b.a.as(1, lite.ActionRun), "stop": b.a.as(1, lite.ActionStop), "settings": b.a.as(2, lite.ActionSettings)} {
		if ans.Code != lite.ActActionsOff {
			t.Errorf("%s with the actions closed: %+v", name, ans)
		}
	}
	reads := b.reads.Load()
	for i := range 20 {
		if ans := b.a.as(1, lite.ActionSettings); ans.Code != lite.ActRateLimited {
			t.Fatalf("request %d over the limit of all requests with the actions closed: %+v", i, ans)
		}
	}
	if b.reads.Load() != reads {
		t.Errorf("%d reads for requests over the limit", b.reads.Load()-reads)
	}
}

// What one action allocates with the real files, cold and warm (R17). Cold: the first action
// after the daemon's start had no settings read before it (it has one in nmbd: startSpeed), and
// the first action after root changed its file (that one is real: whoever reads first pays the
// parse). The figures are logged; the warm ones must hold the bound.
func TestVerifyR2ColdAndWarmAllocation(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector changes what is allocated")
	}
	b := newActBed(t, actRootConf)
	first := allocBytes(func() { b.a.Settings() })
	warm := allocBytes(func() { b.a.Settings() })
	conf := filepath.Join(b.conf, speedconf.FileName)
	writeFile(t, conf, actRootConf+"parallel = 2\n", 0o644)
	changed := allocBytes(func() { b.a.Settings() })
	// a root file as large as a real one: the example file's size, comments and other sections
	big := actRootConf + strings.Repeat("# a comment line of a real nmb.conf, about sixty bytes long ....\n", 150) + "[data_cap]\nwired_mb = 100\n"
	writeFile(t, conf, big, 0o644)
	changedBig := allocBytes(func() { b.a.Settings() })
	warmBig := allocBytes(func() { b.a.Settings() })
	b.clk.Advance(time.Hour)
	save := allocBytes(func() { b.save(actPassword, "duration", "9", "streams", "2") })
	b.clk.Advance(time.Hour)
	run := allocBytes(func() { b.a.Run() })
	b.clk.Advance(time.Hour)
	stop := allocBytes(func() { b.a.Stop() })
	b.clk.Advance(time.Hour)
	reset := allocBytes(func() { b.a.Reset(b.confirm(actPassword)) })
	t.Logf("bytes allocated by one action (int size %d): first GET with nothing read before %d; warm GET %d; GET after root changed a small file %d; "+
		"GET after root changed a %d B file %d; warm GET on it %d; save %d; start %d; stop %d; reset %d",
		strconv.IntSize, first, warm, changed, len(big), changedBig, warmBig, save, run, stop, reset)
	for name, n := range map[string]uint64{"warm GET": warm, "warm GET, large file": warmBig, "save": save, "start": run, "stop": stop, "reset": reset} {
		if n > heapBound() {
			t.Errorf("%s allocates %d bytes, the bound is %d", name, n, heapBound())
		}
	}
	for name, n := range map[string]uint64{"the first GET": first, "the GET after root's change": changed, "the GET after root's change of a large file": changedBig} {
		if n > heapBound() {
			t.Logf("COLD over the bound: %s allocates %d bytes (bound %d)", name, n, heapBound())
		}
	}
}
