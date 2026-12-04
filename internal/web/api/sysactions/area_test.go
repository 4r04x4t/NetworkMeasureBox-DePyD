//go:build !router

package sysactions_test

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

	"nmb/internal/sysact"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/sysactions"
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
	res    map[string]sysact.Result
	noHelp bool
	wrote  []string
	peer   string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), peer: "127.0.0.1:40000", res: map[string]sysact.Result{}}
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
	a, err := area.New(area.Deps{
		Result: func(a string) (sysact.Result, error) {
			r, ok := b.res[a]
			if !ok {
				return r, os.ErrNotExist
			}
			return r, nil
		},
		Helper: func() bool { return !b.noHelp },
		Write:  func(p []byte) error { b.wrote = append(b.wrote, string(p)); return nil },
		Random: func(p []byte) error {
			for i := range p {
				p[i] = 0xab
			}
			return nil
		},
		Now:   b.clk.Wall,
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
	r.RemoteAddr, r.Host = b.peer, "localhost"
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

func issueCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Issues []struct {
				Code string `json:"code"`
			} `json:"issues"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	if len(m.Error.Issues) == 0 {
		return ""
	}
	return m.Error.Issues[0].Code
}

func TestRebootNeedsConfirmAndPassword(t *testing.T) {
	b := newBed(t)
	b.signIn()
	ok := `{"confirm":"reboot","current_password":"` + password + `"}`
	for _, body := range []string{`{"current_password":"` + password + `"}`, `{"confirm":"yes","current_password":"` + password + `"}`,
		strings.Replace(ok, password, "wrong", 1)} {
		if w := b.do("POST", "/api/system/reboot", body, true); w.Code == 202 {
			t.Fatalf("accepted %s", body)
		}
	}
	if w := b.do("POST", "/api/system/reboot", ok, false); w.Code == 202 {
		t.Fatal("without CSRF")
	}
	if len(b.wrote) != 0 || len(b.audits) != 0 {
		t.Fatalf("a refused reboot wrote: %v %v", b.wrote, b.audits)
	}
	if w := b.do("POST", "/api/system/reboot", ok, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, err := sysact.ParseWant([]byte(b.wrote[0]))
	if err != nil || got.Action != "reboot" || strings.Contains(b.wrote[0], password) || b.audits[0] != "web_system_reboot:" {
		t.Fatalf("%+v %v %s %v", got, err, b.wrote[0], b.audits)
	}
}

func TestRestartAllowList(t *testing.T) {
	b := newBed(t)
	b.signIn()
	body := func(u string) string {
		return `{"unit":"` + u + `","confirm":"restart","current_password":"` + password + `"}`
	}
	for _, u := range []string{"sshd.service", "nmbd", "../nmbd.service", "nmb-sysact.service"} {
		if w := b.do("POST", "/api/system/restart-services", body(u), true); w.Code == 202 {
			t.Fatalf("accepted %s", u)
		}
	}
	if w := b.do("POST", "/api/system/restart-services", body("nmb-bot.service"), true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(b.wrote) != 1 || !strings.Contains(b.wrote[0], `"unit":"nmb-bot.service"`) || b.audits[0] != "web_system_restart:nmb-bot.service" {
		t.Fatalf("%v %v", b.wrote, b.audits)
	}
}

func TestReadOnlyViews(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/system/tasks", "", false); w.Code == 200 {
		t.Fatal("tasks without a session")
	}
	b.signIn()
	b.res["tasks"] = sysact.Result{ID: "abababababababab", Action: "tasks", Outcome: "ok", Tasks: []sysact.Task{{PID: 1, Name: "init"}}}
	if w := b.do("GET", "/api/system/tasks", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"init"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/system/syslog", `{"unit":"sshd.service"}`, true); w.Code == 202 {
		t.Fatal("journal of a unit off the list")
	}
	if w := b.do("POST", "/api/system/syslog", `{"unit":"system","lines":50}`, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/system/updates/check", `{}`, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(b.wrote) != 2 || !strings.Contains(b.wrote[0], `"action":"journal"`) || !strings.Contains(b.wrote[1], `"action":"updates"`) {
		t.Fatalf("%v", b.wrote)
	}
	b.noHelp = true
	if w := b.do("POST", "/api/system/tasks", `{}`, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("no helper: %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/api/system/actions", "", false); !strings.Contains(w.Body.String(), `"helper":"missing"`) {
		t.Fatalf("%s", w.Body)
	}
}
