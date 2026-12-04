//go:build !router

package upload_test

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

	"nmb/internal/collector/client"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/upload"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password = "correct horse battery"
	colToken = "test-token-2"
)

type upd struct {
	wakes, sends int
}

func (u *upd) Status() client.Status { return client.Status{State: client.StateOff} }
func (u *upd) Wake()                 { u.wakes++ }
func (u *upd) SendNow()              { u.sends++ }

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	saved        client.Settings
	u            *upd
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), saved: client.Defaults(), u: &upd{}}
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
	a, err := upload.New(upload.Deps{Load: func() (client.Settings, error) { return b.saved, nil },
		Save: func(s client.Settings) error { b.saved = s; return nil }, Worker: b.u, BoxUID: func() string { return "nmb-abcd-efgh-jkmn" }})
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

// Owner only; the token is taken, kept on an empty field and never answered; http and bad values
// are refused; the two consents are refused (not_available); send now needs a ready setting.
func TestArea(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/collector", ""); w.Code == 200 {
		t.Fatal("read without a session")
	}
	b.signIn()
	if w := b.send("POST", "/api/collector/send", `{}`); w.Code == 200 || b.u.sends != 0 {
		t.Fatalf("send while off: %d", w.Code)
	}
	w := b.send("POST", "/api/collector/save", `{"enabled":true,"url":"https://c.example","token":"`+colToken+`","interval_min":30}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), colToken) || !strings.Contains(w.Body.String(), `"token_set":true`) ||
		b.saved.Token != colToken || !b.saved.Enabled || b.u.wakes != 1 {
		t.Fatalf("save: %d %s %+v", w.Code, w.Body, b.saved)
	}
	for _, bad := range []string{`{"url":"http://c.example"}`, `{"url":"https://u:p@c.example"}`, `{"token":"a b"}`,
		`{"share_diagnostics":true}`, `{"allow_remote_control":true}`, `{"interval_min":1}`, `{"case_id":"a\u0001"}`} {
		before := b.saved
		if w := b.send("POST", "/api/collector/save", bad); w.Code != 400 || b.saved != before {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := b.send("POST", "/api/collector/save", `{"share_diagnostics":true}`); !strings.Contains(w.Body.String(), "not_available") {
		t.Fatalf("consent: %s", w.Body)
	}
	if w := b.send("POST", "/api/collector/send", `{}`); w.Code != 200 || b.u.sends != 1 || strings.Contains(w.Body.String(), colToken) {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/collector/save", `{"clear_token":true}`); w.Code != 200 || b.saved.Token != "" {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
}

// TestFingerprintSave: a valid pin is stored and shown; a broken one is refused and changes
// nothing; an empty one turns the pin off (back to the chain and name check).
func TestFingerprintSave(t *testing.T) {
	b := newBed(t)
	b.signIn()
	pin := strings.Repeat("ab", 32)
	if w := b.send("POST", "/api/collector/save", `{"fingerprint":"`+pin+`"}`); w.Code != 200 || b.saved.Fingerprint != pin ||
		!strings.Contains(w.Body.String(), pin) {
		t.Fatalf("valid pin: %d %q", w.Code, b.saved.Fingerprint)
	}
	for _, bad := range []string{"xyz", strings.Repeat("a", 63), strings.Repeat("ab:", 31) + "abc"} {
		if w := b.send("POST", "/api/collector/save", `{"fingerprint":"`+bad+`"}`); w.Code != 400 || b.saved.Fingerprint != pin {
			t.Errorf("%q: %d, stored %q", bad, w.Code, b.saved.Fingerprint)
		}
	}
	if w := b.send("POST", "/api/collector/save", `{"fingerprint":""}`); w.Code != 200 || b.saved.Fingerprint != "" {
		t.Fatalf("clear: %d", w.Code)
	}
}
