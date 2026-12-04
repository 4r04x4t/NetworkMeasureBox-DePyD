//go:build !router

package devlog_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/devlog"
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
	sets   []string
	audits []string
	cookie string
	csrf   string
}

func rec(svc, msg string) json.RawMessage {
	return json.RawMessage(`{"time":"2026-12-03T09:00:0` + svc[:1] + `Z","level":"warn","comp":"` + svc + `","event":"message","msg":"` + msg + `"}`)
}

// src is a source that records level changes in the bed.
func (b *bed) src(name string, trace bool) area.Source {
	return area.Source{Name: name, Trace: trace,
		Get: func(context.Context) (svclog.State, error) {
			return svclog.State{Component: name, Level: "info", Configured: "info", Trace: trace}, nil
		},
		Level: func(_ context.Context, l string, m, max int) (svclog.State, error) {
			b.sets = append(b.sets, name+":"+l+":"+strconv.Itoa(m)+":"+strconv.Itoa(max))
			return svclog.State{Component: name, Level: l, Trace: trace}, nil
		},
		Tail: func(_ context.Context, lv, q string, n int) (obslog.Page, error) {
			return obslog.Page{Records: []json.RawMessage{rec(name, name+" line "+lv+" "+q)}}, nil
		}}
}

func diagSettings(context.Context) any {
	return map[string]any{"root": map[string]string{"speedtest.duration": "10"}}
}

func diagServices(context.Context) any { return map[string]string{"bot": "running"} }

func newBed(t *testing.T) *bed { return newBedWith(t, area.MDParts{}) }

func newBedWith(t *testing.T, md area.MDParts) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)}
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
	a, err := area.New(area.Deps{Sources: []area.Source{b.src("nmbd", true), b.src("adblock", false), {Name: "bot"}},
		MaxMinutes: func() int { return 30 }, Now: b.clk.Wall,
		Facts:    func(context.Context) map[string]any { return map[string]any{"version": "x"} },
		Settings: diagSettings, Services: diagServices, MD: md,
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`, true)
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

func (b *bed) do(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		if withCSRF {
			r.Header.Set("X-NMB-CSRF", b.csrf)
		}
	}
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

// Owner only; the levels list marks a service without a socket unavailable.
func TestLevels(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/dev/log-levels", "", false); w.Code == 200 {
		t.Fatal("levels without a session")
	}
	b.signIn()
	w := b.do("GET", "/api/dev/log-levels", "", false)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"name":"bot","available":false`) || !strings.Contains(body, `"max_minutes":30`) {
		t.Fatalf("%d %s", w.Code, body)
	}
}

// A level needs CSRF; minutes over debug_ttl_min and trace where it is not allowed are refused
// before the service is asked; the audit names the service and the level.
func TestSetLevel(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/dev/log-level", `{"component":"nmbd","level":"debug","minutes":10}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	for _, bad := range []string{`{"component":"nmbd","level":"debug","minutes":31}`, `{"component":"adblock","level":"trace","minutes":5}`,
		`{"component":"x","level":"debug","minutes":5}`, `{"component":"nmbd","level":"loud","minutes":5}`, `{"component":"bot","level":"debug","minutes":5}`} {
		if w := b.do("POST", "/api/dev/log-level", bad, true); w.Code == 200 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if len(b.sets) != 0 {
		t.Fatalf("a refused call reached a service: %v", b.sets)
	}
	w := b.do("POST", "/api/dev/log-level", `{"component":"nmbd","level":"trace","minutes":30}`, true)
	if w.Code != 200 || len(b.sets) != 1 || b.sets[0] != "nmbd:trace:30:30" || b.audits[len(b.audits)-1] != "web_log_level_changed:nmbd,trace" {
		t.Fatalf("%d %s %v %v", w.Code, w.Body, b.sets, b.audits)
	}
}

// The logs merge the services in time order and pass the filter on; the bundle holds the facts.
func TestLogsAndDiagnostics(t *testing.T) {
	b := newBed(t)
	b.signIn()
	w := b.do("GET", "/api/dev/logs?level=warn&component=adblock&q=dns", "", false)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, "adblock line warn dns") || strings.Contains(body, "nmbd line") {
		t.Fatalf("%d %s", w.Code, body)
	}
	w = b.do("GET", "/api/dev/logs", "", false)
	body := w.Body.String()
	if w.Code != 200 || strings.Index(body, "adblock line") > strings.Index(body, "nmbd line") || !strings.Contains(body, `"unavailable":["bot"]`) {
		t.Fatalf("order or unavailable: %s", body)
	}
	if w := b.do("GET", "/api/dev/logs?level=loud", "", false); w.Code != 400 {
		t.Fatalf("bad level: %d", w.Code)
	}
	w = b.do("GET", "/api/dev/diagnostics", "", false)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"version":"x"`) || !strings.Contains(body, "nmbd line warn") ||
		!strings.Contains(body, `"speedtest.duration":"10"`) || !strings.Contains(body, `"services":{"bot":"running"}`) {
		t.Fatalf("%d %s", w.Code, body)
	}
}
