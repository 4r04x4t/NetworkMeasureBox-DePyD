//go:build !router

package config_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/config"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

// The test bed: S-01g's real server and the general build's real login (so the password re-check
// and its lock are the login's own), root's nmb.conf in a temporary folder read by speedconf, and
// the override file in memory. Requests go through ServeHTTP (no socket).

const (
	password   = "correct horse battery"
	hashRounds = 10000
	// rootConf lets the page set the speed keys and sets two of them in root's file.
	rootConf = "[web]\nenabled = true\nactions = all\n[iperf]\nduration = 12\n"
)

var limits = speedconf.WebLimits{MaxDuration: 60, MaxStreams: 16}

// store is the override file in memory; it records the order of the steps it sees.
type store struct {
	mu      sync.Mutex
	src     speedconf.Source
	data    []byte
	has     bool
	noStick bool
	failW   bool
	inWrite chan struct{} // when set: Write says it is in and waits for release
	release chan struct{}
	writes  int
	log     *[]string
}

func (s *store) read() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.noStick:
		return nil, speedconf.ErrNoStick
	case !s.has:
		return nil, &statefile.Error{Op: "read", Reason: statefile.ReasonMissing}
	}
	return append([]byte(nil), s.data...), nil
}

func (s *store) Read() speedconf.Settings {
	return speedconf.ReadMerged(s.src, speedconf.Overlay{Read: s.read, Limits: limits})
}

func (s *store) Write(data []byte) error {
	if s.inWrite != nil {
		s.inWrite <- struct{}{}
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.log = append(*s.log, "write")
	switch {
	case s.noStick:
		return speedconf.ErrNoStick
	case s.failW:
		return errors.New("disk on fire")
	}
	s.data, s.has = append([]byte(nil), data...), true
	s.writes++
	return nil
}

func (s *store) Remove() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.log = append(*s.log, "remove")
	if s.noStick {
		return speedconf.ErrNoStick
	}
	s.data, s.has = nil, false
	s.writes++
	return nil
}

func (s *store) file() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.data)
}

// recordingAuth is the real login, with every Confirm noted in the step log.
type recordingAuth struct {
	*login.General
	log *[]string
	mu  *sync.Mutex
}

func (r recordingAuth) Confirm(peer netip.Addr, token string, pw []byte) lite.LoginAnswer {
	r.mu.Lock()
	*r.log = append(*r.log, "confirm")
	r.mu.Unlock()
	return r.General.Confirm(peer, token, pw)
}

type bed struct {
	t      testing.TB
	clk    *fake.FakeClock
	st     *store
	srv    *server.Server
	login  *login.General
	audits []string
	steps  []string
	stepMu sync.Mutex
	cookie string
	csrf   string
	area   *config.Area
}

func newBed(t testing.TB, root string, opts ...func(*config.Deps)) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil)}
	dir := t.TempDir()
	conf := filepath.Join(dir, "etc")
	if err := os.Mkdir(conf, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, speedconf.FileName), []byte(root), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
		t.Fatal(err)
	}
	b.st = &store{src: speedconf.Source{Folder: conf, Owner: uint32(os.Getuid())}, log: &b.steps} // #nosec G115 -- a uid fits
	b.login = newLogin(t, b.clk, dir)
	d := config.Deps{Clock: b.clk, Settings: b.st, Table: speedconf.NewWebTable(limits),
		Root: b.st.src, Audit: func(event string, names []string) { b.audits = append(b.audits, event+":"+strings.Join(names, ",")) }}
	for _, o := range opts {
		o(&d)
	}
	area, err := config.New(d)
	if err != nil {
		t.Fatal(err)
	}
	u, err := ui.Load()
	if err != nil {
		t.Fatal(err)
	}
	auth := recordingAuth{General: b.login, log: &b.steps, mu: &b.stepMu}
	b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: auth,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	b.area = area
	if err := area.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	b.signIn()
	return b
}

func newLogin(t testing.TB, clk *fake.FakeClock, dir string) *login.General {
	t.Helper()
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
	l, err := login.NewGeneral(login.GeneralConfig{Config: login.Config{Clock: clk, Path: path, Owner: own, Random: random},
		OwnPath: filepath.Join(dir, "own-web-login"), OwnOwner: own})
	if err != nil {
		t.Fatal(err)
	}
	l.SetIterations(hashRounds)
	return l
}

func (b *bed) signIn() {
	b.t.Helper()
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	if a.status != 200 {
		b.t.Fatalf("login: %d %s", a.status, a.body)
	}
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.body, &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.header.Get("Set-Cookie"), server.CookieName+"="), ";")
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) json(t testing.TB) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.body, &m); err != nil {
		t.Fatalf("body %q: %v", a.body, err)
	}
	return m
}

func (a answer) errorOf(t testing.TB) map[string]any {
	t.Helper()
	e, _ := a.json(t)["error"].(map[string]any)
	return e
}

func (a answer) code(t testing.TB) string {
	t.Helper()
	c, _ := a.errorOf(t)["code"].(string)
	return c
}

// do sends one request with the session; the clock moves a second first (rate a, login spacing).
func (b *bed) do(method, target, body string) answer {
	b.t.Helper()
	b.clk.Advance(time.Second)
	var r *http.Request
	if method == "POST" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-NMB-CSRF", b.csrf)
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.RemoteAddr = "127.0.0.1:40000"
	r.Host = "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return answer{status: w.Code, header: w.Header(), body: w.Body.Bytes()}
}

func (b *bed) get() map[string]any {
	b.t.Helper()
	a := b.do("GET", "/api/config", "")
	if a.status != 200 {
		b.t.Fatalf("config.get: %d %s", a.status, a.body)
	}
	return a.json(b.t)
}

// set posts a change set with the right password; the clock first passes the area's 10-s gap.
func (b *bed) set(members string) answer {
	b.t.Helper()
	b.clk.Advance(10 * time.Second)
	sep := ""
	if members != "" {
		sep = ","
	}
	return b.do("POST", "/api/config", `{`+members+sep+`"current_password":"`+password+`"}`)
}

func (b *bed) stepLog() []string {
	b.stepMu.Lock()
	defer b.stepMu.Unlock()
	return append([]string(nil), b.steps...)
}

func meta(t testing.TB, m map[string]any, name string) map[string]any {
	t.Helper()
	all, _ := m["config_meta"].(map[string]any)
	one, ok := all[name].(map[string]any)
	if !ok {
		t.Fatalf("no config_meta for %s: %v", name, m["config_meta"])
	}
	return one
}
