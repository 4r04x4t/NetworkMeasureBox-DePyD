//go:build !router

package portfwd_test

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
	"nmb/internal/web/api/portfwd"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const password = "correct horse battery"

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	saved        []portfwd.Rule
	sent         [][]portfwd.Rule
	reply        portfwd.Reply
	audits       int
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), reply: portfwd.Reply{Applied: true, Index: -1}}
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
	a, err := portfwd.New(portfwd.Deps{Load: func() ([]portfwd.Rule, error) { return b.saved, nil },
		Save: func(r []portfwd.Rule) error { b.saved = r; return nil },
		Send: func(_ context.Context, r []portfwd.Rule) (portfwd.Reply, error) {
			b.sent = append(b.sent, r)
			return b.reply, nil
		},
		State: func(context.Context) (portfwd.State, error) {
			return portfwd.State{Router: true, Active: len(b.saved)}, nil
		},
		Audit: func(string, []string) { b.audits++ }})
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

// Owner only; a rule list is sent to netd and kept when netd takes it; netd's refusal is an
// issue of the refused rule and keeps the old list; bad forms never reach netd.
func TestArea(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/portforward", ""); w.Code == 200 {
		t.Fatal("read without a session")
	}
	if w := b.send("POST", "/api/portforward/save", `{"rules":["tcp 8443 192.0.2.10 443"]}`); w.Code == 200 || len(b.sent) != 0 {
		t.Fatal("save without a session")
	}
	b.signIn()
	w := b.send("POST", "/api/portforward/save", `{"rules":["tcp 8443 192.0.2.10 443","udp 27015 192.0.2.11 27015"]}`)
	if w.Code != 200 || len(b.saved) != 2 || b.saved[1].Proto != "udp" || !strings.Contains(w.Body.String(), `"active":2`) {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	b.reply = portfwd.Reply{Code: "port_in_use", Index: 1}
	w = b.send("POST", "/api/portforward/save", `{"rules":["tcp 8443 192.0.2.10 443","tcp 22 192.0.2.10 22"]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"field":"rules[1]"`) || !strings.Contains(w.Body.String(), "port_in_use") || b.saved[1].Proto != "udp" {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	n := len(b.sent)
	for _, bad := range []string{`{"rules":["tcp 0 192.0.2.10 1"]}`, `{"rules":["icmp 1 192.0.2.10 1"]}`, `{"rules":["tcp 1 2001:db8::1 1"]}`,
		`{"rules":["tcp 1 192.0.2.10"]}`, `{}`, `{"rules":"tcp 1 192.0.2.10 1"}`} {
		if w := b.send("POST", "/api/portforward/save", bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if len(b.sent) != n {
		t.Error("a bad form reached netd")
	}
	for _, rep := range []portfwd.Reply{{Applied: true, Code: "save_failed", Index: -1}, {Code: "busy", Index: -1}, {Index: -1}} {
		b.reply = rep
		if w := b.send("POST", "/api/portforward/save", `{"rules":["tcp 9000 192.0.2.12 80"]}`); w.Code == 200 || len(b.saved) != 2 || b.audits != 1 {
			t.Errorf("%+v: %d saved %v audits %d", rep, w.Code, b.saved, b.audits)
		}
	}
	b.reply = portfwd.Reply{Applied: true, Index: -1}
	if w := b.send("POST", "/api/portforward/save", `{"rules":[]}`); w.Code != 200 || len(b.saved) != 0 {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
}
