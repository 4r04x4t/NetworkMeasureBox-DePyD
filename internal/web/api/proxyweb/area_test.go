//go:build !router

package proxyweb_test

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

	"nmb/internal/proxy"
	"nmb/internal/pwhash"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/proxyweb"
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
	st     proxy.Status
	sent   []proxy.Settings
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
		Call: func(_ context.Context, r proxy.CtlRequest) (proxy.CtlReply, error) {
			if r.Verb == "settings.set" {
				b.sent = append(b.sent, *r.Settings)
			}
			st := b.st
			return proxy.CtlReply{OK: true, Status: &st}, nil
		},
		Rand:  rand.Reader,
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

// The proxy password goes to the service as a hash only; a new user needs a password; a wrong
// web password changes nothing; the status never holds a hash.
func TestSave(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/proxy", "", false); w.Code == 200 {
		t.Fatal("without a session")
	}
	b.signIn()
	cp := `,"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/proxy/settings", `{"enabled":true,"username":"me","port":8443`+cp, true); issueCode(w) != "required" {
		t.Fatalf("no password: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/proxy/settings", `{"enabled":true,"username":"me","password":"long enough","port":8443,"ports":["443","08"]`+cp, true); issueCode(w) != "invalid" {
		t.Fatalf("bad port: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/proxy/settings", `{"enabled":true,"username":"me","password":"long enough","port":8443,"current_password":"wrong"}`, true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong web password: %d %s", w.Code, w.Body)
	}
	if len(b.sent) != 0 {
		t.Fatal("a refused save reached the service")
	}
	w := b.do("POST", "/api/proxy/settings", `{"enabled":true,"username":"me","password":"long enough","port":8443,"ports":["443","8443"]`+cp, true)
	if w.Code != 200 || len(b.sent) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s := b.sent[0]
	if !strings.HasPrefix(s.Hash, "$pbkdf2") || strings.Contains(s.Hash, "long enough") || len(s.Ports) != 2 || s.User != "me" {
		t.Fatalf("%+v", s)
	}
	if ok, _ := pwhash.Verify("long enough", s.Hash); !ok {
		t.Fatal("the hash does not verify")
	}
	b.st = proxy.Status{Enabled: true, Configured: true, User: "me", Port: 8443}
	if w := b.do("POST", "/api/proxy/settings", `{"enabled":false,"username":"me","port":8443`+cp, true); w.Code != 200 || b.sent[1].Hash != "" {
		t.Fatalf("keep the stored hash: %d %s %+v", w.Code, w.Body, b.sent)
	}
	if body := b.do("GET", "/api/proxy", "", false).Body.String(); strings.Contains(body, "pbkdf2") {
		t.Fatal(body)
	}
}
