//go:build !router

package swupdate_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/update"
	"nmb/internal/web/api/swupdate"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
)

type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	srv    *server.Server
	checks int
	stages int
	err    error
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
	dir := t.TempDir()
	path := filepath.Join(dir, "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	h, err := login.NewHash([]byte(password), hashRounds, random)
	if err != nil {
		t.Fatal(err)
	}
	if err := login.WriteFile(path, h.Format(), own); err != nil {
		t.Fatal(err)
	}
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: b.clk, Path: path, Owner: own, Random: random},
		OwnPath: filepath.Join(dir, "own"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	l.SetIterations(hashRounds)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: l,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	a, err := swupdate.New(b.deps())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) deps() swupdate.Deps {
	offer := update.Offered{Available: true, Version: "1.2.0", Commit: "bbbb", Installed: "aaaa"}
	return swupdate.Deps{
		Status: func() update.Status { return update.Status{State: update.StateIdle} },
		Check:  func(context.Context) (update.Offered, error) { b.checks++; return offer, b.err },
		Stage:  func(context.Context) (update.Offered, error) { b.stages++; return offer, b.err },
		Audit:  func(e string, _ []string) { b.audits = append(b.audits, e) }}
}

func (b *bed) signIn() {
	a := b.do("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	if a.Code != 200 {
		b.t.Fatalf("login: %d %s", a.Code, a.Body)
	}
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *bed) do(target, body string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest("POST", target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-NMB-CSRF", b.csrf)
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

func errCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error.Code
}

func (b *bed) get(target string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest("GET", target, nil)
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

func answer(t *testing.T, w *httptest.ResponseRecorder) swupdate.Body {
	t.Helper()
	var a swupdate.Body
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return a
}

// Owner only; nothing is fetched without the owner's POST; install re-asks the password.
func TestUpdateArea(t *testing.T) {
	b := newBed(t)
	for _, p := range []string{"/api/update/check", "/api/update/apply"} {
		if w := b.do(p, `{}`); w.Code == 200 {
			t.Fatalf("%s without a session: %d", p, w.Code)
		}
	}
	if w := b.get("/api/update"); w.Code == 200 {
		t.Fatal("status without a session")
	}
	b.signIn()
	if a := answer(t, b.get("/api/update")); a.State != "idle" || b.checks+b.stages != 0 {
		t.Fatalf("status %+v; fetches %d", a, b.checks+b.stages)
	}
	if a := answer(t, b.do("/api/update/check", `{}`)); a.State != "available" || !a.Available || a.Version != "1.2.0" || b.checks != 1 {
		t.Fatalf("check %+v", a)
	}
	if w := b.do("/api/update/apply", `{}`); w.Code == 200 || b.stages != 0 {
		t.Fatalf("install without the password: %d", w.Code)
	}
	if w := b.do("/api/update/apply", `{"current_password":"wrong password"}`); errCode(w) != server.CodeBadCredentials || b.stages != 0 {
		t.Fatalf("install with a wrong password: %d %s", w.Code, w.Body)
	}
	if a := answer(t, b.do("/api/update/apply", `{"current_password":"`+password+`"}`)); a.State != "staged" || b.stages != 1 {
		t.Fatalf("install %+v", a)
	}
	b.err = update.ErrNoKey
	if a := answer(t, b.do("/api/update/check", `{}`)); a.State != "failed" || a.Error != "no_release_key" {
		t.Fatalf("no key %+v", a)
	}
	if strings.Join(b.audits, ",") != "web_update_checked,web_update_staged,web_update_checked" {
		t.Fatalf("audits %v", b.audits)
	}
}
