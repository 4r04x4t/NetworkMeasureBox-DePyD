//go:build !router

package crashes_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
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
	"nmb/internal/web/api/crashes"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

const (
	password   = "correct horse battery"
	hashRounds = 10000
)

type memFile struct {
	b      []byte
	broken bool
}

func (m *memFile) Read() ([]byte, error) {
	if m.broken {
		return nil, errors.New("io")
	}
	return m.b, nil
}
func (m *memFile) Write(b []byte) error { m.b = b; return nil }
func (m *memFile) Remove() error        { m.b = nil; return nil }

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	file         *memFile
	audits       []string
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil), file: &memFile{}}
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
	if b.srv, err = server.New(server.Config{Clock: b.clk, UI: u, Auth: l,
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }}); err != nil {
		t.Fatal(err)
	}
	a, err := crashes.New(crashes.Deps{Files: b.file, Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) }})
	if err != nil || a.Register(b.srv) != nil {
		t.Fatal(err)
	}
	return b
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

func (b *bed) signIn() {
	a := b.send("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func TestMain(m *testing.M) { host.Main(m) }

func mask(s string) string { return strings.ReplaceAll(s, "hunter2", "[secret]") }

// RESET-C1: a trace is kept once, masked, cut to MaxLines at a line end; the list holds at most
// MaxEntries, newest first.
func TestAdd(t *testing.T) {
	trace := []byte("panic: token=hunter2\n" + strings.Repeat("goroutine 1 frame\n", 50))
	l, ok := crashes.Add(nil, crashes.Trace{Program: "nmbd", Version: "abc", Found: 5, Text: trace}, mask)
	if !ok || len(l) != 1 || strings.Contains(l[0].Head, "hunter2") || strings.Count(l[0].Head, "\n") != crashes.MaxLines-1 || l[0].Bytes != len(trace) {
		t.Fatalf("%+v", l)
	}
	if _, again := crashes.Add(l, crashes.Trace{Text: trace}, mask); again {
		t.Fatal("the same trace twice")
	}
	for i := range crashes.MaxEntries + 3 {
		l, _ = crashes.Add(l, crashes.Trace{Found: int64(i), Text: []byte{byte('a' + i)}}, mask)
	}
	if len(l) != crashes.MaxEntries || l[0].Found != crashes.MaxEntries+2 {
		t.Fatalf("bound: %d %d", len(l), l[0].Found)
	}
	if h := crashes.Head([]byte(strings.Repeat("x", crashes.MaxBytes+10)), mask); h != "" {
		t.Fatalf("a cut line was kept: %d", len(h))
	}
	if _, ok := crashes.Add(nil, crashes.Trace{}, mask); ok {
		t.Fatal("an empty trace was kept")
	}
	if _, err := crashes.Parse([]byte(`{"x":1}`)); err == nil {
		t.Fatal("not a list")
	}
}

// RESET-C2: list and clear are the owner's; clear needs CSRF and YES and is audited.
func TestRoutes(t *testing.T) {
	b := newBed(t)
	l, _ := crashes.Add(nil, crashes.Trace{Program: "nmbd", Found: 1, Text: []byte("panic: x\n")}, mask)
	b.file.b, _ = json.Marshal(l)
	if w := b.send("GET", "/api/crashes", ""); w.Code == 200 {
		t.Fatal("a list without a session")
	}
	if w := b.send("POST", "/api/crashes/clear", `{"confirm":"YES"}`); w.Code == 200 || b.file.b == nil {
		t.Fatal("a clear without a session")
	}
	b.signIn()
	if w := b.send("GET", "/api/crashes", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"program":"nmbd"`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	csrf := b.csrf
	b.csrf = "wrong"
	if w := b.send("POST", "/api/crashes/clear", `{"confirm":"YES"}`); w.Code == 200 || b.file.b == nil {
		t.Fatal("a clear without CSRF")
	}
	b.csrf = csrf
	if w := b.send("POST", "/api/crashes/clear", `{"confirm":"yes"}`); w.Code != 400 || b.file.b == nil {
		t.Fatalf("a clear without YES: %d", w.Code)
	}
	if w := b.send("POST", "/api/crashes/clear", `{"confirm":"YES"}`); w.Code != 200 || b.file.b != nil || len(b.audits) != 1 {
		t.Fatalf("clear: %d %s %v", w.Code, w.Body, b.audits)
	}
	b.file.broken = true
	if w := b.send("GET", "/api/crashes", ""); w.Code == 200 {
		t.Fatal("a broken list answered")
	}
}

// FuzzParse: Parse never panics and never answers more than MaxEntries.
func FuzzParse(f *testing.F) {
	f.Add([]byte(`[{"id":"a","found_ts":1,"program":"nmbd","head":"x","bytes":1}]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if l, err := crashes.Parse(b); err == nil && len(l) > crashes.MaxEntries {
			t.Fatal("over the bound")
		}
	})
}
