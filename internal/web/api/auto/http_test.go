//go:build !router

package auto_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/ookla"
	"nmb/internal/speed/runner"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/auto"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const password = "correct horse battery"

type fakeRunner struct{ asked []string }

func (f *fakeRunner) Status() runner.Status { return runner.Status{} }
func (f *fakeRunner) SubmitIperfServer(_ budget.Origin, hp string) (int64, bool, error) {
	f.asked = append(f.asked, hp)
	if hp != "192.0.2.11:5201" {
		return 0, false, runner.ErrServerNotListed
	}
	return 7, false, nil
}

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	r            *fakeRunner
	list         func() ([]ookla.ServerInfo, string, error)
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), r: &fakeRunner{}}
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
	a, err := auto.New(auto.Deps{Clock: b.clk, Runner: b.r, Settings: func() speedconf.Settings { return speedconf.Settings{} },
		Auto:         func() runner.Auto { return runner.Auto{Cron: "0 * * * *"} },
		OoklaServers: func(context.Context) ([]ookla.ServerInfo, string, error) { return b.list() }})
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

// Owner only; a bad server is refused before the runner; a server not configured is 400
// not_listed; a test starts a speed job; one a minute.
func TestRoutes(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/automation", ""); w.Code == 200 {
		t.Fatal("read without a session")
	}
	b.signIn()
	if w := b.send("GET", "/api/automation", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"cron"`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"server":"a b:1"}`, `{"server":"192.0.2.11"}`, `{}`, `{"server":"192.0.2.11:5201","x":1}`} {
		if w := b.send("POST", "/api/automation/test_server", body); w.Code != 400 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if len(b.r.asked) != 0 {
		t.Fatalf("the runner was asked: %v", b.r.asked)
	}
	if w := b.send("POST", "/api/automation/test_server", `{"server":"192.0.2.99:5201"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "not_listed") {
		t.Fatalf("not listed: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/automation/test_server", `{"server":"192.0.2.11:5201"}`); w.Code != 202 || !strings.Contains(w.Body.String(), `"speed-7"`) {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/automation/test_server", `{"server":"192.0.2.11:5201"}`); w.Code != 429 {
		t.Fatalf("second test within a minute: %d", w.Code)
	}
}

// AUTO follow-up: the Ookla server list: owner only; the list as the service gives it, its
// rate limit 429, a test running 409, no service 503.
func TestOoklaServers(t *testing.T) {
	b := newBed(t)
	b.list = func() ([]ookla.ServerInfo, string, error) {
		return []ookla.ServerInfo{{ID: 2265, Sponsor: "SzemerNet", Location: "Szeged", Country: "Hungary"}}, "", nil
	}
	if w := b.send("GET", "/api/automation/ookla_servers", ""); w.Code == 200 {
		t.Fatal("read without a session")
	}
	b.signIn()
	w := b.send("GET", "/api/automation/ookla_servers", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":2265`) || !strings.Contains(w.Body.String(), `"distance_given":false`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for code, want := range map[string]int{"rate_limited": 429, "busy": 409} {
		b.list = func() ([]ookla.ServerInfo, string, error) { return nil, code, nil }
		if w := b.send("GET", "/api/automation/ookla_servers", ""); w.Code != want {
			t.Errorf("%s: %d", code, w.Code)
		}
	}
	b.list = func() ([]ookla.ServerInfo, string, error) { return nil, "", errors.New("no socket") }
	if w := b.send("GET", "/api/automation/ookla_servers", ""); w.Code != 503 {
		t.Errorf("no service: %d", w.Code)
	}
}
