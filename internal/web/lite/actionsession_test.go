package lite

import (
	"strconv"
	"strings"
	"testing"
)

// Package RT-WEB-2, fix round 3: every action reaches the daemon with a number for its session
// (the daemon gives each session its own share of the requests): the same number for every
// route of one session, another one for another session, and never the token or a part of it.
func TestActionCarriesItsSession(t *testing.T) {
	b, fa, act := actionBed(t)
	fa.set(otherToken, true)
	form := "password=secret-password-1&port=5202"
	for _, token := range []string{goodToken, otherToken, goodToken} {
		with := func(raw string) string { return strings.Replace(raw, cookie(goodToken), cookie(token), 1) }
		for name, r := range map[string]response{
			"settings": b.do("GET /api/settings HTTP/1.1\r\nHost: "+ownHost+"\r\n"+cookie(token), ""),
			"run":      b.do(with(post("/api/speed/run", ownOrigin)), ""),
			"stop":     b.do(with(post("/api/speed/stop", ownOrigin)), ""),
			"save":     b.do(with(post("/api/settings/save", ownOrigin)), form),
			"reset":    b.do(with(post("/api/settings/reset", ownOrigin)), "password=secret-password-1"),
		} {
			if r.status != 200 {
				t.Fatalf("%s: %d %s", name, r.status, r.body)
			}
		}
	}
	act.mu.Lock()
	got := append([]uint64(nil), act.sessions...)
	act.mu.Unlock()
	if len(got) != 15 {
		t.Fatalf("%d actions reached the daemon", len(got))
	}
	for i, n := range got {
		want := got[0]
		if i >= 5 && i < 10 {
			want = got[5]
		}
		if n != want {
			t.Errorf("action %d has the session number %d, want %d", i, n, want)
		}
	}
	if got[0] == got[5] {
		t.Fatalf("two sessions have one number: %d", got[0])
	}
	for _, n := range []uint64{got[0], got[5]} {
		for _, text := range []string{strconv.FormatUint(n, 16), strconv.FormatUint(n, 10)} {
			if strings.Contains(goodToken+otherToken, text) {
				t.Errorf("the session number %s is a part of a token", text)
			}
		}
	}
}
