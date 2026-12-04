//go:build !router

package ts_test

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
	"sync"
	"testing"
	"time"

	"nmb/internal/tailscale"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/ts"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
	link       = "https://login.tailscale.com/a/0123abcd"
)

// client is a fake internal/tailscale client: it records every call.
type client struct {
	mu      sync.Mutex
	calls   []string
	changes []tailscale.Change
	err     error
	state   tailscale.Status
	key     string
}

func (c *client) Read(_ context.Context, _ time.Time, withLink bool) (tailscale.Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.state
	if withLink {
		l := link
		st.LoginURL = &l
	}
	return st, c.err
}

func (c *client) note(s string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, s)
	return c.err
}

func (c *client) SetRunning(_ context.Context, on bool, _ time.Time) error {
	if on {
		return c.note("up")
	}
	return c.note("down")
}
func (c *client) Logout(context.Context) error { return c.note("logout") }
func (c *client) LoginAuthKey(_ context.Context, key string) error {
	c.mu.Lock()
	c.key = key
	c.mu.Unlock()
	return c.note("key")
}
func (c *client) Apply(_ context.Context, ch tailscale.Change, _ time.Time) error {
	c.mu.Lock()
	c.changes = append(c.changes, ch)
	c.mu.Unlock()
	return c.note("apply")
}

type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	srv    *server.Server
	c      *client
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil),
		c: &client{state: tailscale.Status{State: tailscale.StateNeedsLogin}}}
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
	a, err := area.New(area.Deps{Clock: b.clk, Client: b.c,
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

// TestOwnerOnly (N15-R9): without a session neither the status (with its login link) nor a
// change is served.
func TestOwnerOnly(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/tailscale", "", false); w.Code != 401 || strings.Contains(w.Body.String(), link) {
		t.Fatalf("status without a session: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/tailscale/up", `{"current_password":"`+password+`"}`, false); w.Code == 200 {
		t.Fatal("up without a session")
	}
	if len(b.c.calls) != 0 {
		t.Fatalf("calls %v", b.c.calls)
	}
	b.signIn()
	if w := b.do("GET", "/api/tailscale", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), link) {
		t.Fatalf("owner's status: %d %s", w.Code, w.Body)
	}
}

// TestCSRFAndConfirm: a change needs the CSRF token and the right password; only then is the
// daemon called, and the audit line has names only.
func TestCSRFAndConfirm(t *testing.T) {
	b := newBed(t)
	b.signIn()
	body := `{"current_password":"` + password + `","exit_node":"nEXIT1","accept_routes":true}`
	if w := b.do("POST", "/api/tailscale/set", body, false); w.Code != 403 || errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF token: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/tailscale/set", strings.Replace(body, password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.c.calls) != 0 {
		t.Fatalf("called before the checks: %v", b.c.calls)
	}
	if w := b.do("POST", "/api/tailscale/set", body, true); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	ch := b.c.changes[0]
	if *ch.ExitNode != "nEXIT1" || !*ch.AcceptRoutes || ch.SetRoutes || ch.AdvertiseExitNode != nil {
		t.Fatalf("change %+v", ch)
	}
	if len(b.audits) != 1 || b.audits[0] != "web_tailscale_changed:tailscale.set,exit_node,accept_routes" {
		t.Fatalf("audits %v", b.audits)
	}
	for _, a := range b.audits {
		if strings.Contains(a, "nEXIT1") || strings.Contains(a, link) {
			t.Fatalf("a value in the audit line: %s", a)
		}
	}
}

func TestActions(t *testing.T) {
	b := newBed(t)
	b.signIn()
	pw := `{"current_password":"` + password + `"}`
	for _, p := range []string{"up", "down", "logout"} {
		if w := b.do("POST", "/api/tailscale/"+p, pw, true); w.Code != 200 {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if strings.Join(b.c.calls, ",") != "up,down,logout" {
		t.Fatalf("calls %v", b.c.calls)
	}
	b.c.err = tailscale.ErrForbidden
	if w := b.do("POST", "/api/tailscale/down", pw, true); w.Code != 403 {
		t.Fatalf("not operator: %d %s", w.Code, w.Body)
	}
	b.c.err = tailscale.ErrNotRunning
	if w := b.do("GET", "/api/tailscale", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"not_running"`) {
		t.Fatalf("not running: %d %s", w.Code, w.Body)
	}
}

func TestSetRefusals(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for _, body := range []string{
		`{"current_password":"` + password + `"}`,
		`{"current_password":"` + password + `","advertise_routes":["0.0.0.0/0"]}`,
		`{"current_password":"` + password + `","advertise_routes":["10.0.0.1/8"]}`,
		`{"current_password":"` + password + `","run_ssh":true}`,
		`{"current_password":"` + password + `","accept_routes":"yes"}`,
	} {
		if w := b.do("POST", "/api/tailscale/set", body, true); w.Code != 400 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if len(b.c.calls) != 0 {
		t.Fatalf("calls %v", b.c.calls)
	}
	if w := b.do("POST", "/api/tailscale/set", `{"current_password":"`+password+`","advertise_routes":[]}`, true); w.Code != 200 {
		t.Fatalf("clearing routes: %d %s", w.Code, w.Body)
	}
	if ch := b.c.changes[0]; !ch.SetRoutes || len(ch.AdvertiseRoutes) != 0 {
		t.Fatalf("change %+v", ch)
	}
}

// TS-UI: the SSH and accept-DNS switches, and the auth key login (checked, sent once, never in
// the audit line or the answer).
func TestTSUISetAndKey(t *testing.T) {
	b := newBed(t)
	b.signIn()
	pw := `"current_password":"` + password + `"`
	if w := b.do("POST", "/api/tailscale/set", `{`+pw+`,"tailscale_ssh":true,"accept_dns":false}`, true); w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if ch := b.c.changes[0]; ch.RunSSH == nil || !*ch.RunSSH || ch.AcceptDNS == nil || *ch.AcceptDNS {
		t.Fatalf("change %+v", ch)
	}
	for _, bad := range []string{`"auth_key":"x"`, `"auth_key":"tskey-auth-abc\u0000defghijklmn"`, `"auth_key":""`} {
		if w := b.do("POST", "/api/tailscale/login_key", `{`+pw+`,`+bad+`}`, true); w.Code != 400 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	key := "tskey-auth-kAbCdE1CNTRL-0123456789abcdef"
	w := b.do("POST", "/api/tailscale/login_key", `{`+pw+`,"auth_key":"`+key+`"}`, true)
	if w.Code != 200 || b.c.key != key || strings.Contains(w.Body.String(), key) {
		t.Fatalf("key: %d %s", w.Code, w.Body)
	}
	if last := b.audits[len(b.audits)-1]; last != "web_tailscale_changed:tailscale.login_key,auth_key" {
		t.Fatalf("audit %q", last)
	}
	if w := b.do("POST", "/api/tailscale/login_key", `{"auth_key":"`+key+`"}`, true); w.Code != 400 {
		t.Fatalf("no password: %d", w.Code)
	}
}
