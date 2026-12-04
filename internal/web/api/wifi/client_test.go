//go:build !router

package wifi_test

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
	area "nmb/internal/web/api/wifi"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

const (
	password   = "correct horse battery"
	hashRounds = 10000
)

type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	srv    *server.Server
	calls  []area.ClientRequest
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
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
	a, err := area.New(func(context.Context) (any, error) { return map[string]string{"state": "ok"}, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.WithClient(area.Client{}); err == nil {
		t.Fatal("a client without its parts")
	}
	err = a.WithClient(area.Client{
		Call: func(_ context.Context, r area.ClientRequest) (any, error) {
			b.calls = append(b.calls, r)
			return map[string]any{"station": map[string]string{"state": "connecting"}, "confirm_by_ts": 1}, nil
		},
		Caps:  func(context.Context) (any, error) { return map[string]any{"radios": []any{}}, nil },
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

const joinBody = `{"ssid":"cafe","passphrase":"cafe pass 1","save":true,"current_password":"` + password + `"}`

// A join goes to nmb-netd with its values after the password; the audit names the route only.
func TestJoinRoute(t *testing.T) {
	b := newBed(t)
	if w := b.do("POST", "/api/wifi/join", joinBody, true); w.Code == 200 || len(b.calls) != 0 {
		t.Fatalf("signed out: %d", w.Code)
	}
	b.signIn()
	if w := b.do("POST", "/api/wifi/join", joinBody, false); w.Code == 200 || len(b.calls) != 0 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	w := b.do("POST", "/api/wifi/join", `{"ssid":"cafe","passphrase":"cafe pass 1","current_password":"wrong one"}`, true)
	if errCode(w) != server.CodeBadCredentials || len(b.calls) != 0 {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/wifi/join", joinBody, true); w.Code != 200 {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	c := b.calls[0]
	if c.Op != area.RouteJoin || c.SSID != "cafe" || c.Pass != "cafe pass 1" || !c.Save || c.Open {
		t.Fatalf("call %+v", c)
	}
	if len(b.audits) != 1 || b.audits[0] != "web_wifi_client:wifi.join" {
		t.Fatalf("audit %v", b.audits)
	}
}

// Names and passphrases that cannot be a network are refused before nmb-netd.
func TestJoinRouteRefusals(t *testing.T) {
	b := newBed(t)
	b.signIn()
	pw := `,"current_password":"` + password + `"}`
	for _, body := range []string{
		`{"ssid":""` + pw, `{"ssid":"` + strings.Repeat("x", 33) + `"` + pw, `{"ssid":"a\nb"` + pw,
		`{"ssid":"a","passphrase":"` + strings.Repeat("p", 65) + `"` + pw, `{"ssid":"a","passphrase":"x\ty"` + pw,
		`{"ssid":"a","psk":"12345678"` + pw, `{"ssid":"a","open":"yes"` + pw,
	} {
		if w := b.do("POST", "/api/wifi/join", body, true); w.Code == 200 {
			t.Errorf("accepted %s", body)
		}
	}
	if len(b.calls) != 0 {
		t.Fatalf("a refused body reached nmb-netd: %+v", b.calls)
	}
}

func TestSavedAndConfirmRoutes(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for _, r := range []struct{ method, path, body, op string }{
		{"GET", "/api/wifi/saved", "", area.RouteSaved},
		{"POST", "/api/wifi/confirm", `{}`, area.RouteConfirm},
		{"POST", "/api/wifi/saved/delete", `{"ssid":"cafe"}`, area.RouteDelete},
		{"POST", "/api/wifi/saved/activate", `{"ssid":"cafe","current_password":"` + password + `"}`, area.RouteActivate},
	} {
		if w := b.do(r.method, r.path, r.body, true); w.Code != 200 || b.calls[len(b.calls)-1].Op != r.op {
			t.Fatalf("%s: %d %s", r.path, w.Code, w.Body)
		}
	}
	if w := b.do("POST", "/api/wifi/saved/activate", `{"ssid":"cafe"}`, true); w.Code == 200 {
		t.Fatal("activate without the password")
	}
	if w := b.do("GET", "/api/wifi/capabilities", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "radios") {
		t.Fatalf("capabilities: %d %s", w.Code, w.Body)
	}
}
