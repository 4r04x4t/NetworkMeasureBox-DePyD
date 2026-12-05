//go:build !router

package server_test

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// Prerequisite P3 of brief S-02 (section 9): Request.Confirm re-checks the password for the
// request's own session through the login, counted by the login limiter; Request.SessionKey is an
// opaque per-session key, never the raw token.

// confirmProbe is a made-up area route that re-checks the password sent and shows what an area
// sees of the session; it keeps every Request it was given for the token search.
type confirmProbe struct {
	mu   sync.Mutex
	seen []*server.Request
}

func (p *confirmProbe) routes() []server.Route {
	h := func(r *server.Request) server.Answer {
		p.mu.Lock()
		p.seen = append(p.seen, r)
		p.mu.Unlock()
		out := map[string]any{"key": r.SessionKey()}
		if r.Body.Has("pw") {
			out["result"] = r.Confirm([]byte(r.Body.Str("pw"))).Result
		}
		return server.Answer{Body: out}
	}
	return []server.Route{
		{ID: "t.confirm", Method: http.MethodPost, Pattern: "/api/t/confirm", Role: server.RoleOwner, Rate: server.RateAction,
			Body: []server.Field{{Name: "pw", Kind: server.KindStr, Min: 1, Max: 128}}, Handler: h},
		{ID: "t.key", Method: http.MethodGet, Pattern: "/api/t/key", Role: server.RoleAnyone, Rate: server.RateRead, Handler: h},
	}
}

func probeAnswer(t *testing.T, a answer) (key, result string) {
	t.Helper()
	if a.status != 200 {
		t.Fatalf("probe: %d %s", a.status, a.body)
	}
	var out struct{ Key, Result string }
	if err := json.Unmarshal(a.body, &out); err != nil {
		t.Fatal(err)
	}
	return out.Key, out.Result
}

// TestP3_ConfirmCountsTowardLoginLock: a right password confirms; wrong ones count as failed
// logins of the peer, so after the login's limit even a right login is refused as locked.
func TestP3_ConfirmCountsTowardLoginLock(t *testing.T) {
	p := &confirmProbe{}
	b := newBed(t, nil, p.routes()...)
	s := b.signIn()
	b.clk.Advance(time.Second)
	if _, res := probeAnswer(t, b.post("/api/t/confirm", `{"pw":"`+password+`"}`, s.headers()...)); res != "ok" {
		t.Fatalf("right password: %q", res)
	}
	for i := range 3 {
		b.clk.Advance(time.Second)
		_, res := probeAnswer(t, b.post("/api/t/confirm", fmt.Sprintf(`{"pw":"wrong %d"}`, i), s.headers()...))
		if res != "failed" {
			t.Fatalf("wrong password %d: %q", i, res)
		}
	}
	b.clk.Advance(time.Second)
	want(t, "login after failed re-checks", b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`),
		429, server.CodeLoginLocked)
	if _, res := probeAnswer(t, b.post("/api/t/confirm", `{"pw":"`+password+`"}`, s.headers()...)); res != "locked" {
		t.Fatalf("re-check while locked: %q, want locked", res)
	}
	b.noSecretInRefusals()
}

// TestP3_ConfirmWithoutSession: a request without a session gets no_session and no hash.
func TestP3_ConfirmWithoutSession(t *testing.T) {
	r := &server.Request{}
	pw := []byte("anything")
	if got := r.Confirm(pw).Result; got != "no_session" {
		t.Fatalf("no session: %q", got)
	}
	if string(pw) != string(make([]byte, len(pw))) {
		t.Fatal("the password bytes were not cleared")
	}
	if r.SessionKey() != "" {
		t.Fatal("a key without a session")
	}
}

// TestP3_SessionKeyOpaque: one key per session, stable across requests, different between
// sessions, empty without a session, and never the token in any form.
func TestP3_SessionKeyOpaque(t *testing.T) {
	p := &confirmProbe{}
	b := newBed(t, nil, p.routes()...)
	s1 := b.signIn()
	k1, _ := probeAnswer(t, b.get("/api/t/key", s1.headers()...))
	k1b, _ := probeAnswer(t, b.get("/api/t/key", s1.headers()...))
	s2 := b.signIn()
	k2, _ := probeAnswer(t, b.get("/api/t/key", s2.headers()...))
	k0, _ := probeAnswer(t, b.get("/api/t/key"))
	if k1 == "" || k1 != k1b || k1 == k2 || k0 != "" {
		t.Fatalf("keys: %q %q %q none %q", k1, k1b, k2, k0)
	}
	for _, s := range []session{s1, s2} {
		raw, err := base64.RawURLEncoding.DecodeString(s.cookie)
		if err != nil {
			t.Fatal(err)
		}
		forms := []string{s.cookie, hex.EncodeToString(raw), strings.ToUpper(hex.EncodeToString(raw)),
			base64.StdEncoding.EncodeToString(raw), string(raw)}
		for _, k := range []string{k1, k2} {
			if overlaps(k, forms) {
				t.Fatalf("the session key holds the token")
			}
		}
		// No area can obtain the raw token: no Request an area was given shows it in any form,
		// its unexported fields included (%#v prints them).
		p.mu.Lock()
		for _, r := range p.seen {
			dump := fmt.Sprintf("%#v %+v", *r, *r)
			if holdsAny(dump, forms[:4]) {
				t.Fatalf("a Request carries the token: %s", dump)
			}
		}
		p.mu.Unlock()
	}
}

// TestP3_SessionKeyPerProcess: two servers (two processes) key one token differently.
func TestP3_SessionKeyPerProcess(t *testing.T) {
	b1 := newBed(t, nil)
	b2 := newBed(t, nil)
	token := strings.Repeat("ab", 32)
	k1, k2 := server.SessionKeyOf(b1.srv, token), server.SessionKeyOf(b2.srv, token)
	if k1 == k2 || len(k1) != 43 || k1 != server.SessionKeyOf(b1.srv, token) {
		t.Fatalf("keys %q %q", k1, k2)
	}
}

// overlaps: k holds one of forms, or one of forms holds k.
func overlaps(k string, forms []string) bool {
	for _, f := range forms {
		if strings.Contains(k, f) || strings.Contains(f, k) {
			return true
		}
	}
	return false
}

// holdsAny: text holds one of forms.
func holdsAny(text string, forms []string) bool {
	for _, f := range forms {
		if strings.Contains(text, f) {
			return true
		}
	}
	return false
}
