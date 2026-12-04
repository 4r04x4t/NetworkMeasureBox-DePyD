//go:build !router

package storage_test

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

	"errors"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/boxinfo"
	area "nmb/internal/web/api/storage"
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
	cleans int
	synced bool
	fail   bool
	noDB   bool
	peer   string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T, noDB bool) *bed {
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
	d := area.Deps{
		Disk:     func() *boxinfo.Disk { return &boxinfo.Disk{TotalBytes: 100, FreeBytes: 40, UsedBytes: 60} },
		Stores:   func() []area.Store { return nil },
		Settings: func() area.Settings { k := int64(7); return area.Settings{KeepDays: &k} },
		Now:      b.clk.Wall,
		Audit:    func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) },
		Cleanup: func(context.Context) (area.Cleaned, error) {
			b.cleans++
			if b.fail {
				return area.Cleaned{}, errors.New("disk I/O")
			}
			return area.Cleaned{Deleted: map[string]int64{"ping_sample": 3}, Synced: b.synced}, nil
		},
	}
	if noDB {
		d.Cleanup = nil
	}
	a, err := area.New(d)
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

const yes = `{"confirm":"YES"}`

// Owner only, CSRF and the confirmation are needed; nothing is cleaned on a refusal.
func TestRefusals(t *testing.T) {
	b := newBed(t, false)
	if w := b.do("GET", "/api/system/storage", "", false); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
	if w := b.do("POST", "/api/system/storage/cleanup", yes, false); w.Code < 400 {
		t.Fatalf("no session taken: %d", w.Code)
	}
	b.signIn()
	for _, c := range []struct {
		body string
		csrf bool
	}{{yes, false}, {`{}`, true}, {`{"confirm":"yes"}`, true}, {`{"confirm":"YES","path":"/etc"}`, true}} {
		if w := b.do("POST", "/api/system/storage/cleanup", c.body, c.csrf); w.Code < 400 {
			t.Fatalf("taken: %s %v", c.body, c.csrf)
		}
	}
	if b.cleans != 0 {
		t.Fatalf("a refused request cleaned %d times", b.cleans)
	}
}

// The view carries the disk, the stored settings and absent ones as null; a cleanup answers
// what it deleted and whether the clock allowed deleting by age, and is audited.
func TestViewAndCleanup(t *testing.T) {
	b := newBed(t, false)
	b.signIn()
	w := b.do("GET", "/api/system/storage", "", false)
	for _, want := range []string{`"total_bytes":100`, `"keep_days":7`, `"min_free_mb":null`, `"cleanup":true`, `"stores":[]`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s missing: %d %s", want, w.Code, w.Body)
		}
	}
	w = b.do("POST", "/api/system/storage/cleanup", yes, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":"clock_not_synced"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.synced = true
	w = b.do("POST", "/api/system/storage/cleanup", yes, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":"done"`) || !strings.Contains(w.Body.String(), `"ping_sample":3`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.fail = true
	if w := b.do("POST", "/api/system/storage/cleanup", yes, true); errCode(w) != "unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(b.audits) != 3 {
		t.Fatalf("%v", b.audits)
	}
}

// Without a history database the cleanup is unavailable and the view says so.
func TestNoDatabase(t *testing.T) {
	b := newBed(t, true)
	b.signIn()
	if w := b.do("GET", "/api/system/storage", "", false); !strings.Contains(w.Body.String(), `"cleanup":false`) {
		t.Fatalf("%s", w.Body)
	}
	if w := b.do("POST", "/api/system/storage/cleanup", yes, true); errCode(w) != "unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
