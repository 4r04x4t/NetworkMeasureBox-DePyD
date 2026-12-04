//go:build !router

package ddns_test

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

	dd "nmb/internal/dyndns"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/ddns"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password  = "correct horse battery"
	duckToken = "00000000-0000-0000-0000-00000000000a"
)

type upd struct {
	wakes, sends int
}

func (u *upd) Status() dd.Status { return dd.Status{Result: dd.ResultOff} }
func (u *upd) Wake()             { u.wakes++ }
func (u *upd) Once(context.Context, dd.Settings) dd.Status {
	u.sends++
	return dd.Status{Result: dd.ResultOK}
}

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	saved        dd.Settings
	u            *upd
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), saved: dd.Defaults(), u: &upd{}}
	dir := t.TempDir()
	path := filepath.Join(dir, "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	random := func(p []byte) error { _, err := rand.Read(p); return err }
	h, err := login.NewHash([]byte(password), 10000, random)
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
	l.SetIterations(10000)
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: l,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	a, err := ddns.New(ddns.Deps{Load: func() (dd.Settings, error) { return b.saved, nil },
		Save: func(s dd.Settings) error { b.saved = s; return nil }, Updater: b.u})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) signIn() {
	a := b.send("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *bed) send(method, target, body string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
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

// Owner only; the token is taken, kept on an empty field, never answered; bad values are
// refused whole; update now needs a ready setting.
func TestArea(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/dyndns", ""); w.Code == 200 {
		t.Fatal("read without a session")
	}
	b.signIn()
	if w := b.send("POST", "/api/dyndns/update", `{}`); w.Code == 200 || b.u.sends != 0 {
		t.Fatalf("update while off: %d", w.Code)
	}
	w := b.send("POST", "/api/dyndns/save", `{"enabled":true,"domain":"mybox","token":"`+duckToken+`","update_interval_min":5}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), duckToken) || !strings.Contains(w.Body.String(), `"token_set":true`) ||
		b.saved.Token != duckToken || !b.saved.Enabled || b.saved.IntervalMin != 5 || b.u.wakes != 1 {
		t.Fatalf("save: %d %s %+v", w.Code, w.Body, b.saved)
	}
	if w := b.send("POST", "/api/dyndns/save", `{"domain":"other","token":""}`); w.Code != 200 || b.saved.Token != duckToken || b.saved.Domain != "other" {
		t.Fatalf("keep token: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"token":"not-a-uuid"}`, `{"domain":"a.b c"}`, `{"provider":"dynv6"}`, `{"custom_ip":"::1"}`,
		`{"update_interval_min":0}`, `{"provider":"other"}`, `{"secret":1}`} {
		before := b.saved
		if w := b.send("POST", "/api/dyndns/save", bad); w.Code != 400 || b.saved != before {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := b.send("POST", "/api/dyndns/update", `{}`); w.Code != 200 || b.u.sends != 1 || strings.Contains(w.Body.String(), duckToken) {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	if w := b.send("GET", "/api/dyndns", ""); w.Code != 200 || strings.Contains(w.Body.String(), duckToken) || !strings.Contains(w.Body.String(), `"fqdn":"`+(dd.Settings{Provider: dd.ProviderDuckDNS, Domain: "other"}).FQDN()+`"`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/dyndns/save", `{"clear_token":true}`); w.Code != 200 || b.saved.Token != "" {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
}
