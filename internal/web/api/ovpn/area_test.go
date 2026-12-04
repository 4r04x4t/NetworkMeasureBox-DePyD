//go:build !router

package ovpn_test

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
	area "nmb/internal/web/api/ovpn"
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
	calls  []string
	status string
	rep    area.Reply
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil),
		status: `{"state":"running","settings":{"enabled":true,"proto":"udp","port":1194,"subnet":"10.9.0.0/24","subnet_ipv6":"","dns":null,` +
			`"public_endpoint":"","lan_access":false},"clients":[{"name":"Phone_1","serial":"ab","created":1,"not_after":2,"online":true,` +
			`"session":{"rx_bytes":12,"tx_bytes":3}}],"forwarding":{"state":"active","forwarding":true},"dns_source":"box"}`}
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
		Call: func(_ context.Context, r area.Request) (area.Reply, error) {
			b.calls = append(b.calls, r.Verb+":"+r.Name+":"+r.Endpoint+":"+string(r.Settings))
			if r.Verb == "status" {
				return area.Reply{OK: true, Status: json.RawMessage(b.status)}, nil
			}
			return b.rep, nil
		},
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

// N-14c: the owner only; the view passes the status without the serial; text where a code
// belongs is refused.
func TestStatus(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/openvpn", "", false); w.Code == 200 {
		t.Fatal("a view without a session")
	}
	b.signIn()
	w := b.do("GET", "/api/openvpn", "", false)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"dns_source":"box"`) || !strings.Contains(body, `"dns":[]`) || strings.Contains(body, "serial") {
		t.Fatalf("get: %d %s", w.Code, body)
	}
	b.status = `{"state":"<b>","dns_source":"list"}`
	if w := b.do("GET", "/api/openvpn", "", false); errCode(w) != server.CodeUnavailable {
		t.Fatalf("a bad record: %d %s", w.Code, w.Body)
	}
}

// N-14c: an add needs CSRF, a valid name and the owner's password before the service is asked;
// the profile comes back once with its file name; the audit names the client, never the key.
func TestAdd(t *testing.T) {
	b := newBed(t)
	b.signIn()
	ok := `{"name":"Phone_1","endpoint":"vpn.example","current_password":"` + password + `"}`
	if w := b.do("POST", "/api/openvpn/clients", ok, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := b.do("POST", "/api/openvpn/clients", strings.Replace(ok, "Phone_1", "a.b", 1), true); w.Code != 400 {
		t.Fatalf("bad name: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/openvpn/clients", strings.Replace(ok, password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.calls) != 0 {
		t.Fatal("the service was asked before the checks")
	}
	b.rep = area.Reply{OK: true, Issued: json.RawMessage(`{"name":"Phone_1","profile":"client\n<key>\nSECRET\n</key>\n"}`)}
	w := b.do("POST", "/api/openvpn/clients", ok, true)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"file_name":"Phone_1.ovpn"`) || !strings.Contains(body, "SECRET") ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("add: %d %s", w.Code, body)
	}
	if len(b.calls) != 1 || b.calls[0] != "client.add:Phone_1:vpn.example:" || len(b.audits) != 1 ||
		b.audits[0] != "web_ovpn_client_added:ovpn.client.add,Phone_1" || strings.Contains(strings.Join(b.audits, ""), "SECRET") {
		t.Fatalf("%v %v", b.calls, b.audits)
	}
	b.rep = area.Reply{OK: true, Issued: json.RawMessage(`{"name":"other","profile":"x"}`)}
	if w := b.do("POST", "/api/openvpn/clients", ok, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("another name's profile passed: %d", w.Code)
	}
	for code, want := range map[string]string{"exists": "exists", "name_reserved": "invalid", "no_endpoint": "not_configured",
		"not_installed": "tool_missing", "issue_failed": "apply_failed", "<x>": "apply_failed"} {
		b.rep = area.Reply{Code: code}
		if w := b.do("POST", "/api/openvpn/clients", ok, true); errCode(w) != want {
			t.Fatalf("%s: %d %s", code, w.Code, w.Body)
		}
	}
}

// N-14c: delete and the switch: CSRF, a valid member, the real outcome.
func TestDeleteAndToggle(t *testing.T) {
	b := newBed(t)
	b.signIn()
	applied := true
	b.rep = area.Reply{OK: true, Applied: &applied}
	if w := b.do("POST", "/api/openvpn/clients/delete", `{"name":"Phone_1"}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := b.do("POST", "/api/openvpn/clients/delete", `{"name":"Phone_1"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":true`) {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	b.rep = area.Reply{Code: "not_found"}
	if w := b.do("POST", "/api/openvpn/clients/delete", `{"name":"Phone_1"}`, true); w.Code != 404 {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	b.rep = area.Reply{OK: true}
	if w := b.do("POST", "/api/openvpn/state", `{"state":"on"}`, true); w.Code != 200 || b.calls[len(b.calls)-2] != "start:::" {
		t.Fatalf("on: %d %s %v", w.Code, w.Body, b.calls)
	}
	b.rep = area.Reply{Code: "not_installed"}
	if w := b.do("POST", "/api/openvpn/state", `{"state":"on"}`, true); w.Code != 503 {
		t.Fatalf("not installed: %d %s", w.Code, w.Body)
	}
}

// N-14c: the typed members become settings.set's change (Python's bare network gets its /24);
// a body out of bounds never reaches the service.
func TestSave(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.rep = area.Reply{OK: true}
	body := `{"proto":"tcp","port":443,"subnet":"10.9.0.0","dns":["192.0.2.53"],"public_endpoint":"vpn.example","lan_access":true}`
	want := `settings.set:::{"proto":"tcp","port":443,"subnet":"10.9.0.0/24","dns":["192.0.2.53"],"public_endpoint":"vpn.example","lan_access":true}`
	if w := b.do("POST", "/api/openvpn/settings", body, true); w.Code != 200 || b.calls[0] != want {
		t.Fatalf("save: %d %s %v", w.Code, w.Body, b.calls)
	}
	b.rep = area.Reply{Code: "invalid"}
	if w := b.do("POST", "/api/openvpn/settings", body, true); w.Code != 400 || !strings.Contains(w.Body.String(), `"field":"settings"`) {
		t.Fatalf("invalid: %d %s", w.Code, w.Body)
	}
	n := len(b.calls)
	for _, bad := range []string{`{"proto":"icmp","port":1,"subnet":"10.9.0.0"}`, `{"proto":"udp","port":70000,"subnet":"10.9.0.0"}`,
		`{"proto":"udp","port":1,"subnet":"10.9.0.0","dns":["a1","b1","c1","d1","e1"]}`, `{"proto":"udp","port":1}`} {
		if w := b.do("POST", "/api/openvpn/settings", bad, true); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if len(b.calls) != n {
		t.Fatalf("a bad body reached the service: %v", b.calls[n:])
	}
}
