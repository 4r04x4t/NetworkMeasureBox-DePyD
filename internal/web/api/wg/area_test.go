//go:build !router

package wg_test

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
	area "nmb/internal/web/api/wg"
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
	saved  []string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil),
		status: `{"supported":true,"enabled":true,"state":"running","link":"nmbwg0","listen_port":51820,"register":"ok","peers_total":1,"peers_online":1,` +
			`"peers":[{"name":"phone","ipv4":"192.0.2.2","public_key":"k","state":"active","online":true,"rx_bytes":12}]}`}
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
		Call: func(_ context.Context, verb, name, ep, key string) (area.Reply, error) {
			b.calls = append(b.calls, verb+":"+name+":"+ep+":"+key)
			if verb == "status" {
				return area.Reply{OK: true, Status: json.RawMessage(b.status)}, nil
			}
			return b.rep, nil
		},
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) },
		Save: func(_ context.Context, change json.RawMessage) (area.Reply, error) {
			b.saved = append(b.saved, string(change))
			return b.rep, nil
		}})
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

// The owner only; the view passes the status; a record with text where a code belongs is refused.
func TestStatus(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/wg", "", false); w.Code == 200 {
		t.Fatal("a view without a session")
	}
	b.signIn()
	w := b.do("GET", "/api/wg", "", false)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"peers_online":1`) || !strings.Contains(body, `"handshake_age_s":null`) {
		t.Fatalf("get: %d %s", w.Code, body)
	}
	b.status = `{"state":"<b>","register":"ok"}`
	if w := b.do("GET", "/api/wg", "", false); errCode(w) != server.CodeUnavailable {
		t.Fatalf("a bad record: %d %s", w.Code, w.Body)
	}
}

// An add needs CSRF, a name32 and the owner's password before the service is asked; the profile
// and QR come back once; the audit names the peer, never a key.
func TestAdd(t *testing.T) {
	b := newBed(t)
	b.signIn()
	ok := `{"name":"phone","endpoint":"192.0.2.1","current_password":"` + password + `"}`
	if w := b.do("POST", "/api/wg/peers", ok, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := b.do("POST", "/api/wg/peers", strings.Replace(ok, "phone", "Phone!", 1), true); w.Code != 400 {
		t.Fatalf("bad name: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/wg/peers", strings.Replace(ok, password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.calls) != 0 {
		t.Fatal("the service was asked before the checks")
	}
	b.rep = area.Reply{OK: true, Issued: json.RawMessage(`{"name":"phone","applied":true,"profile":"[Interface]\nPrivateKey = x\n","qr_png":"iVBORw0K"}`)}
	w := b.do("POST", "/api/wg/peers", ok, true)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"qr_png":"data:image/png;base64,iVBORw0K"`) || !strings.Contains(body, "PrivateKey") ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("add: %d %s", w.Code, body)
	}
	if len(b.calls) != 1 || b.calls[0] != "peer.add:phone:192.0.2.1:" || len(b.audits) != 1 || b.audits[0] != "web_wg_peer_added:wg.peer.add,phone" {
		t.Fatalf("%v %v", b.calls, b.audits)
	}
	for code, want := range map[string]string{"exists": "exists", "removing": "conflict", "not_configured": "not_configured", "apply_failed": "apply_failed", "<x>": "internal"} {
		b.rep = area.Reply{Code: code}
		if w := b.do("POST", "/api/wg/peers", ok, true); errCode(w) != want {
			t.Fatalf("%s: %d %s", code, w.Code, w.Body)
		}
	}
}

// Delete and the switch: CSRF, a valid member, the real outcome.
func TestDeleteAndToggle(t *testing.T) {
	b := newBed(t)
	b.signIn()
	applied := true
	b.rep = area.Reply{OK: true, Applied: &applied}
	if w := b.do("POST", "/api/wg/peers/delete", `{"name":"phone"}`, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":true`) {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	b.rep = area.Reply{Code: "not_found"}
	if w := b.do("POST", "/api/wg/peers/delete", `{"name":"phone"}`, true); w.Code != 404 {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	b.rep = area.Reply{OK: true}
	if w := b.do("POST", "/api/wg/state", `{"state":"on"}`, true); w.Code != 200 || b.calls[len(b.calls)-2] != "start:::" {
		t.Fatalf("on: %d %s %v", w.Code, w.Body, b.calls)
	}
	b.rep = area.Reply{Code: "busy"}
	if w := b.do("POST", "/api/wg/state", `{"state":"off"}`, true); w.Code != 409 {
		t.Fatalf("refused stop: %d %s", w.Code, w.Body)
	}
}

// wg.save: the typed members become settings.set's change; refusals keep their codes; a body
// out of bounds never reaches the service.
func TestSave(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.rep = area.Reply{OK: true}
	body := `{"port":51821,"subnet":"192.0.2.1/24","subnet_ipv6":"","dns":["192.0.2.53"],"public_endpoint":"box.example"}`
	if w := b.do("POST", "/api/wg/settings", body, true); w.Code != 200 || len(b.saved) != 1 ||
		b.saved[0] != `{"port":51821,"subnet":"192.0.2.1/24","subnet_ipv6":"","dns":["192.0.2.53"],"public_endpoint":"box.example"}` {
		t.Fatalf("save: %d %s %v", w.Code, w.Body, b.saved)
	}
	b.rep = area.Reply{Code: "peers_exist"}
	if w := b.do("POST", "/api/wg/settings", body, true); w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"peers_exist"`) {
		t.Fatalf("peers_exist: %d %s", w.Code, w.Body)
	}
	b.rep = area.Reply{Code: "port_reserved"}
	if w := b.do("POST", "/api/wg/settings", body, true); w.Code != 400 || !strings.Contains(w.Body.String(), `"field":"port"`) {
		t.Fatalf("port: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"port":0,"subnet":"192.0.2.1/24"}`, `{"port":70000,"subnet":"192.0.2.1/24"}`,
		`{"port":1,"subnet":"192.0.2.1/24","dns":["a","b","c","d","e"]}`, `{"port":1}`} {
		if w := b.do("POST", "/api/wg/settings", bad, true); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if len(b.saved) != 3 {
		t.Fatalf("a bad body reached the service: %v", b.saved)
	}
}
