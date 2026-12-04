//go:build !router

package compweb_test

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

	comp "nmb/internal/components"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/compweb"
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
	rep    *comp.Report
	noHelp bool
	wrote  []string
	peer   string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), peer: "127.0.0.1:40000"}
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
		Report: func() (comp.Report, error) {
			if b.rep == nil {
				return comp.Report{}, os.ErrNotExist
			}
			return *b.rep, nil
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

func TestActionsOwnerCSRFAndAllowList(t *testing.T) {
	b := newBed(t)
	body := func(id, act, pw string) string {
		return `{"component":"` + id + `","action":"` + act + `","current_password":"` + pw + `"}`
	}
	if w := b.do("POST", "/api/system/components", body("bot", "enable", password), true); w.Code == 202 {
		t.Fatal("without a session")
	}
	b.signIn()
	if w := b.do("POST", "/api/system/components", body("bot", "enable", password), false); w.Code == 202 {
		t.Fatal("without CSRF")
	}
	for _, s := range []string{body("sshd", "install", password), body("../bot", "install", password), body("ookla", "install", password),
		body("bot", "purge", password), body("bot", "install", "wrong"), `{"component":"bot","action":"install"}`,
		`{"component":"bot","action":"enable","package":"nc"}`} {
		if w := b.do("POST", "/api/system/components", s, true); w.Code == 202 {
			t.Fatalf("accepted %s", s)
		}
	}
	if len(b.wrote) != 0 || len(b.audits) != 0 {
		t.Fatalf("a refused action wrote: %v %v", b.wrote, b.audits)
	}
	if w := b.do("POST", "/api/system/components", body("openvpn", "install", password), true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/system/components", `{"component":"bot","action":"disable"}`, true); w.Code != 202 {
		t.Fatalf("disable needs no password: %d %s", w.Code, w.Body)
	}
	got, err := comp.ParseWant([]byte(b.wrote[0]))
	if err != nil || got.ID != "openvpn" || got.Action != "install" || strings.Contains(b.wrote[0], password) {
		t.Fatalf("%+v %v %s", got, err, b.wrote[0])
	}
	if strings.Join(b.audits, " ") != "web_components_install:openvpn web_components_disable:bot" {
		t.Fatalf("%v", b.audits)
	}
}

func TestStateAndNoHelper(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("GET", "/api/system/components", "", false); w.Code != 200 || strings.Contains(w.Body.String(), `"item"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.rep = &comp.Report{RID: "abababababababab", Action: "refresh", Outcome: "ok", Family: "dnf",
		Items: []comp.Item{{ID: "openvpn", State: comp.StRunning, Enabled: true}}}
	w := b.do("GET", "/api/system/components", "", false)
	if !strings.Contains(w.Body.String(), `"state":"running"`) || !strings.Contains(w.Body.String(), `"packages":["openvpn"]`) ||
		!strings.Contains(w.Body.String(), `"delegated":"/speed/engines"`) {
		t.Fatalf("%s", w.Body)
	}
	if w := b.do("POST", "/api/system/components/refresh", `{}`, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.noHelp = true
	if w := b.do("POST", "/api/system/components", `{"component":"bot","action":"enable"}`, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("no helper: %d %s", w.Code, w.Body)
	}
}
