package routerd

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
)

// Package RT-WEB-2, fix round 3: every session's own share of the requests, a failed write, the
// bad actions word noted once per change, and refused requests that ask for no record.

// floodAs asks for the settings n times in one instant as one session: how many were served.
func floodAs(b *actBed, session uint64, n int) (served int) {
	for range n {
		if b.a.as(session, lite.ActionSettings).Code == "" {
			served++
		}
	}
	return served
}

// TestEverySessionHasItsOwnShare (RTWEB2-R6, R15; round 3, R2-2): of one session at most askMost
// requests in askWindow reach the files, however many it sends, and what it sends takes nothing
// from another session: each of the askSessions sessions the login can hold gets its whole share
// in the same window. All of them together are askAll, and that is all the files see.
func TestEverySessionHasItsOwnShare(t *testing.T) {
	if askSessions != login.MaxSessions || askAll != askMost*login.MaxSessions {
		t.Fatalf("%d shares of %d and a ceiling of %d for the login's %d sessions", askSessions, askMost, askAll, login.MaxSessions)
	}
	b := newActBed(t, actRootConf)
	reads, opens := b.reads.Load(), b.opens.Load()
	for round := range 3 {
		for session := uint64(1); session <= askSessions; session++ {
			if got := floodAs(b, session, 200); (got != askMost) != (round > 0) || got > askMost {
				t.Fatalf("round %d, session %d: %d of 200 served, want %d in the first round and none later", round, session, got, askMost)
			}
		}
	}
	if got := [2]int64{b.reads.Load() - reads, b.opens.Load() - opens}; got != [2]int64{askAll, askAll} {
		t.Fatalf("%d sessions flooding in one instant: %v settings reads and stick opens, want %d", askSessions, got, askAll)
	}
	b.clk.Advance(askWindow - time.Nanosecond)
	if got := floodAs(b, 3, 50); got != 0 {
		t.Fatalf("just before the window's end: %d served", got)
	}
	b.clk.Advance(time.Nanosecond)
	if got := floodAs(b, 3, 50) + floodAs(b, 5, 50); got != 2*askMost {
		t.Fatalf("in the next window two sessions were served %d times, want %d", got, 2*askMost)
	}
}

// TestNewSessionsCannotMintRequests (round 3, R2-2): a login makes a new session, and a new
// session a new share; however many sessions are made in one window, askAll requests reach the
// files and no more, and the shares kept are askSessions (no memory grows with the sessions).
// Then one session that floods and three new ones in every window (more sessions over the time
// than there are shares, so shares are taken over) leave a session that asks within its share
// served in every window. (Sessions made faster than that need the password each, at most one a
// second: whoever has the password can fill the ceiling; brief 6.3 says so.)
func TestNewSessionsCannotMintRequests(t *testing.T) {
	b := newActBed(t, actRootConf)
	reads := b.reads.Load()
	served := 0
	for session := uint64(100); session < 400; session++ {
		served += floodAs(b, session, 2*askMost)
	}
	if got := b.reads.Load() - reads; got != askAll || served != askAll {
		t.Fatalf("300 new sessions in one window: %d served, %d settings reads, want %d", served, got, askAll)
	}
	b.clk.Advance(askWindow)
	const owner, flooder = 7, 8
	for window := range 30 {
		floodAs(b, flooder, 100)
		if got := floodAs(b, owner, 1); got != 1 {
			t.Fatalf("window %d: the owner's one request was refused beside a flooding session", window)
		}
		for i := range uint64(3) {
			floodAs(b, 1000+uint64(window)*100+i, 100) // #nosec G115 -- a small count
		}
		if got := floodAs(b, owner, askMost); got != askMost-1 {
			t.Fatalf("window %d: the owner's session was served %d more times, want %d", window, got, askMost-1)
		}
		b.clk.Advance(askWindow)
	}
}

// TestOneSessionCannotHoldAnotherOutThroughTheDaemon (round 3, R2-2): through the web server and
// the real login: one session's cookie floods the settings route, a second session of the same
// owner is still served; the flooding one is told to wait.
func TestOneSessionCannotHoldAnotherOutThroughTheDaemon(t *testing.T) {
	b, l, first, done := actionDaemon(t, &stubEngine{}, confWebOn)
	b.clk.Advance(2 * time.Second) // past the spacing of hashes
	status, head, _ := webDo(t, l, loginRaw(secretPassword))
	_, rest, _ := strings.Cut(head, lite.CookieName+"=")
	second, _, _ := strings.Cut(rest, ";")
	if status != 204 || second == "" || second == first {
		t.Fatalf("a second login: %d %s", status, head)
	}
	get := func(token string) int {
		status, _, _ := webDo(t, l, "GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nCookie: "+lite.CookieName+"="+token+"\r\n\r\n")
		return status
	}
	served, limited := 0, 0
	for range 40 {
		switch get(first) {
		case 200:
			served++
		case 429:
			limited++
		}
	}
	if served != askMost || limited != 40-askMost {
		t.Fatalf("40 requests of one session: %d served, %d told to wait; want %d and %d", served, limited, askMost, 40-askMost)
	}
	for i := range askMost {
		if status := get(second); status != 200 {
			t.Fatalf("request %d of the second session beside the flooding one: %d", i+1, status)
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	hasNone(t, b.out.String(), first, second)
}

// TestWriteThatFailsIsStoreFailed (RTWEB2-R10, attack 11; round 3, R2-3): a write the file
// system refuses is answered store_failed, for a change and for a reset: nothing is counted as
// a change, no line is queued, the settings' limit is not used up, root's values hold. The
// failure is a real one: a folder that is not empty stands where the file belongs, so the
// rename over it and its removal fail.
func TestWriteThatFailsIsStoreFailed(t *testing.T) {
	b := newActBed(t, actRootConf)
	path := filepath.Join(b.stick, speedconf.OverrideFile)
	mkdirMode(t, path, 0o700)
	writeFile(t, filepath.Join(path, "kept"), "x", 0o600)
	for name, do := range map[string]func() lite.ActionAnswer{
		"a change": func() lite.ActionAnswer { return b.save(actPassword, "duration", "7") },
		"a reset":  func() lite.ActionAnswer { return b.a.Reset(b.confirm(actPassword)) },
	} {
		if ans := do(); ans.Code != lite.ActStoreFailed || ans.Body != nil || ans.Login != nil {
			t.Errorf("%s over a folder that cannot be replaced: %+v", name, ans)
		}
	}
	lines, _, _ := b.a.tick()
	s := b.read()
	if len(lines) != 0 || memberOf(b.a.members(), "web_settings_changes") != nil || b.hashes.Load() != 2 || s.Iperf.Duration != 5 {
		t.Errorf("after two failed writes: %d lines, members %+v, %d password checks, duration %d", len(lines), b.a.members(), b.hashes.Load(), s.Iperf.Duration)
	}
	if names := entryNames(t, b.stick); len(names) != 1 {
		t.Errorf("a failed write left something in the stick's folder: %v", names)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	// a failed write did not count in the settings' limit: the next change is taken at once
	if v := savedValues(t, b.save(actPassword, "duration", "7")); v["duration"].Source != speedconf.SourceWeb {
		t.Errorf("a change after the failed ones: %+v", v)
	}
}

// TestBadActionsWordIsNotedOncePerChange (brief D1; round 3, R2-3): what the loop is told of a
// bad [web] actions word: once when it is first read, not again at any later read of the same
// file, again when the file changed and still has such a word, and again after a good word.
// (The logger folds the same line within a minute, so the daemon's own test cannot tell "once
// per change" from "at every read"; this one can.)
func TestBadActionsWordIsNotedOncePerChange(t *testing.T) {
	var seen webSeen
	read := func(bad bool, sum uint64) bool {
		s := speedconf.Settings{Sum: sum}
		s.Web.ActionsBad = bad
		seen.note(&s)
		return seen.takeWarn()
	}
	for i, c := range []struct {
		bad  bool
		sum  uint64
		want bool
	}{{false, 1, false}, {true, 2, true}, {true, 2, false}, {true, 2, false}, {true, 3, true}, {true, 3, false}, {false, 4, false},
		{true, 3, true}, {true, 3, false}, {false, 3, false}, {true, 0, true}, {true, 0, false}} {
		if got := read(c.bad, c.sum); got != c.want {
			t.Errorf("read %d (bad %v, sum %d): a line asked for %v, want %v", i, c.bad, c.sum, got, c.want)
		}
	}
	// many reads between two ticks are one line
	for range 50 {
		s := speedconf.Settings{Sum: 9}
		s.Web.ActionsBad = true
		seen.note(&s)
	}
	if !seen.takeWarn() || seen.takeWarn() {
		t.Error("50 reads of one bad file are not exactly one line")
	}
}

// TestRefusedRequestsAskForNoRecord (round 3, R2-5): a request that is refused (by a limit, by
// root's switch, as busy, for a bad value) is counted and does not mark the record for the next
// tick; an accepted action does.
func TestRefusedRequestsAskForNoRecord(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.a.tick()
	if got := floodAs(b, 1, 100); got != askMost {
		t.Fatalf("%d served", got)
	}
	if ans := b.saveAs(2, actPassword, "duration", "99"); ans.Code != lite.ActInvalid {
		t.Fatalf("a bad value: %+v", ans)
	}
	b.rootConf(actRootConf + "[web]\nactions = off\n")
	if ans := b.a.as(2, lite.ActionRun); ans.Code != lite.ActActionsOff {
		t.Fatalf("with the actions off: %+v", ans)
	}
	if _, _, dirty := b.a.tick(); dirty || memberOf(b.a.members(), "web_action_refused") != int64(100-askMost+2) {
		t.Errorf("98 refused requests: the record is asked for (%v), members %+v", dirty, b.a.members())
	}
	b.rootConf(actRootConf)
	if ans := b.a.as(3, lite.ActionRun); ans.Code != "" {
		t.Fatalf("run: %+v", ans)
	}
	if _, _, dirty := b.a.tick(); !dirty {
		t.Error("a started test does not ask for the record")
	}
}

// The actions as most tests ask for them: all of one session (number 0), the owner's. A test of
// the sessions' shares names the session (as).
func (a *webActions) Settings() lite.ActionAnswer { return a.as(0, lite.ActionSettings) }
func (a *webActions) Run() lite.ActionAnswer      { return a.as(0, lite.ActionRun) }
func (a *webActions) Stop() lite.ActionAnswer     { return a.as(0, lite.ActionStop) }

func (a *webActions) Reset(confirm lite.Confirm) lite.ActionAnswer {
	return a.Do(lite.ActionRequest{Kind: lite.ActionReset, Confirm: confirm})
}

func (a *webActions) Save(fields []lite.Field, confirm lite.Confirm) lite.ActionAnswer {
	return a.Do(lite.ActionRequest{Kind: lite.ActionSave, Fields: fields, Confirm: confirm})
}

// as is an action without a body of the session with that number.
func (a *webActions) as(session uint64, kind int) lite.ActionAnswer {
	return a.Do(lite.ActionRequest{Kind: kind, Session: session})
}
