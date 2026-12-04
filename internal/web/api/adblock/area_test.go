//go:build !router

package adblock_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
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
	area "nmb/internal/web/api/adblock"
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
	calls  []bool
	acts   []area.Action
	code   string
	status string
	stats  string // "": the Stats dep answers an error
	ok     bool
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), ok: true,
		status: `{"state":"on","listening":{"link":"eth1","addr":"198.51.100.1/24"},"today":{"queries":10,"blocked":4,"blocked_share":0.4,"counted_since_ts":1764720000},` +
			`"set_size":1200,"lists":[{"id":"adaway","enabled":true,"active":true},{"id":"x","enabled":false}],"upstreams":[{"addr":"203.0.113.53:53","state":"ok"}],"updating":false}`}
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
		Status: func(context.Context) (json.RawMessage, error) { return json.RawMessage(b.status), nil },
		SetState: func(_ context.Context, on bool) (bool, string, error) {
			b.calls = append(b.calls, on)
			return b.ok, "invalid", nil
		},
		Do: func(_ context.Context, a area.Action) (bool, string, error) {
			b.acts = append(b.acts, a)
			return b.code == "", b.code, nil
		},
		Stats: func(context.Context) (json.RawMessage, error) {
			if b.stats == "" {
				return nil, errors.New("down")
			}
			return json.RawMessage(b.stats), nil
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

// The owner only; the view carries the counts and no upstream address; the switch needs CSRF
// and a valid state before the blocker is asked; a refusal is the blocker's code.
func TestAdblockArea(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/adblock", "", false); w.Code == 200 {
		t.Fatal("a view without a session")
	}
	b.signIn()
	w := b.do("GET", "/api/adblock", "", false)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"blocked":4`) || !strings.Contains(body, `"blocked_share":0.4`) || !strings.Contains(body, `"listening":true`) ||
		!strings.Contains(body, `"lists_enabled":1`) || strings.Contains(body, "203.0.113.53") || strings.Contains(body, "198.51.100.1") {
		t.Fatalf("get: %d %s", w.Code, body)
	}
	b.status = `{"state":"<b>"}`
	if w := b.do("GET", "/api/adblock", "", false); errCode(w) != server.CodeUnavailable {
		t.Fatalf("a bad record: %d %s", w.Code, w.Body)
	}
}

// The switch needs CSRF and a valid state before the blocker is asked; a refusal is the
// blocker's code; the audit line names the route and the state only.
func TestAdblockSwitch(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/adblock/state", `{"state":"off"}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/adblock/state", `{"state":"maybe"}`, true); w.Code != 400 || len(b.calls) != 0 {
		t.Fatalf("bad state: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/adblock/state", `{"state":"off"}`, true); w.Code != 200 || len(b.calls) != 1 || b.calls[0] {
		t.Fatalf("off: %d %s %v", w.Code, w.Body, b.calls)
	}
	b.ok = false
	if w := b.do("POST", "/api/adblock/state", `{"state":"on"}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid") {
		t.Fatalf("refusal: %d %s", w.Code, w.Body)
	}
	if len(b.audits) != 1 || b.audits[0] != "web_adblock_state_changed:adblock.state,off" {
		t.Fatalf("audit %v", b.audits)
	}
}

// Slice b: pause in minutes, update, a preset on or off, an allow or deny name; CSRF and bounds
// before the blocker is asked; busy and refusals are the blocker's; the audit never holds a
// rule's name.
func TestAdblockManage(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/adblock/pause", `{"minutes":5}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	for _, c := range []struct{ path, body string }{{"/api/adblock/pause", `{"minutes":5}`}, {"/api/adblock/update", `{}`},
		{"/api/adblock/lists", `{"preset":"adaway","enabled":false}`}, {"/api/adblock/rules", `{"kind":"deny","name":"ads.example","enabled":true}`}} {
		if w := b.do("POST", c.path, c.body, true); w.Code != 200 {
			t.Fatalf("%s: %d %s", c.path, w.Code, w.Body)
		}
	}
	a := b.acts
	if got := fmt.Sprintln(len(a), a[0].Seconds, a[1].Verb, a[2].Preset, *a[2].Enabled, a[3].Kind, a[3].Name, *a[3].Enabled); got != "4 300 update adaway false deny ads.example true\n" {
		t.Fatalf("%s", got)
	}
	for _, a := range b.audits {
		if strings.Contains(a, "ads.example") {
			t.Fatalf("a rule name in the audit: %v", b.audits)
		}
	}
	for _, c := range []struct{ path, body string }{{"/api/adblock/pause", `{"minutes":0}`}, {"/api/adblock/pause", `{"minutes":1441}`},
		{"/api/adblock/lists", `{"preset":"../x","enabled":true}`}, {"/api/adblock/rules", `{"kind":"regex","name":"a","enabled":true}`}} {
		if w := b.do("POST", c.path, c.body, true); w.Code != 400 {
			t.Errorf("%s %s: %d", c.path, c.body, w.Code)
		}
	}
	if len(b.acts) != 4 {
		t.Fatal("a bad body reached the blocker")
	}
}

// The blocker's refusals are named: busy, and a full rule list.
func TestAdblockRefused(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.code = "busy"
	if w := b.do("POST", "/api/adblock/update", `{}`, true); errCode(w) != "busy" {
		t.Fatalf("busy: %d %s", w.Code, w.Body)
	}
	b.code = "full"
	if w := b.do("POST", "/api/adblock/rules", `{"kind":"allow","name":"a.example","enabled":true}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), `"full"`) {
		t.Fatalf("full: %d %s", w.Code, w.Body)
	}
}

// The view lists the presets without their address and the owner's rules.
func TestAdblockView(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.status = `{"state":"on","today":{},"lists":[{"id":"adaway","name":"AdAway","url":"https://adaway.example/hosts","licence":"CC-BY-3.0","terms":"attribution","enabled":true,"names":9}],` +
		`"allow":["ok.example"],"deny":["ads.example","<b>"]}`
	w := b.do("GET", "/api/adblock", "", false)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "adaway.example") || !strings.Contains(body, `"terms":"attribution"`) || !strings.Contains(body, `"allow":["ok.example"]`) ||
		!strings.Contains(body, `"deny":["ads.example"]`) {
		t.Fatalf("%d %s", w.Code, body)
	}
}
