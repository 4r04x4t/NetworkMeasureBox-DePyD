//go:build !router

package capweb_test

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

	c "nmb/internal/capture"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/capweb"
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
	f      c.Folder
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
	b.f = c.Folder{Path: t.TempDir()}
	a, err := area.New(area.Deps{F: b.f, Links: func() []string { return []string{"eth1"} },
		Random: func(p []byte) error {
			for i := range p {
				p[i] = 0xab
			}
			return nil
		},
		Now:   b.clk.Wall,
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

// helper plays nmb-capture: a finished capture with a file, or a running one.
func (b *bed) helper(state string) {
	st := c.Status{ID: "0123456789abcdef", State: state, Updated: b.clk.Wall().Unix() + 60, Classes: map[string]c.Count{"udp": {Packets: 2, Bytes: 60}}}
	if err := b.f.WriteAtomic(c.StatusName, mustJSON(st)); err != nil {
		b.t.Fatal(err)
	}
	if state == c.StDone {
		w, err := b.f.Create(c.PcapName)
		if err != nil {
			b.t.Fatal(err)
		}
		_, _ = w.Write([]byte("pcapdata"))
		_ = w.Close()
		now := b.clk.Wall()
		_ = os.Chtimes(filepath.Join(b.f.Path, c.PcapName), now, now)
	}
}

func mustJSON(v any) []byte { j, _ := json.Marshal(v); return j }

// Owner only; a link that is not the box's, a time over the limit, a port with icmp, free
// filter text and a start while one runs write nothing; a good start writes one closed request.
func TestStartRefusals(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/capture", "", false); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
	if w := b.do("POST", "/api/capture/start", `{"iface":"eth1","secs":5}`, false); w.Code < 400 {
		t.Fatal("no session: taken")
	}
	b.signIn()
	if w := b.do("POST", "/api/capture/start", `{"iface":"eth1","secs":5}`, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{
		`{"iface":"eth9","secs":5}`, `{"iface":"lo","secs":5}`, `{"iface":"eth1","secs":121}`, `{"iface":"eth1","secs":0}`,
		`{"iface":"eth1","secs":5,"proto":"icmp","port":22}`, `{"iface":"eth1","secs":5,"filter":"tcp port 22"}`,
		`{"iface":"eth1","secs":5,"host":"example.org"}`, `{"iface":"eth1","secs":5,"proto":"sctp"}`,
	} {
		if w := b.do("POST", "/api/capture/start", body, true); w.Code < 400 {
			t.Fatalf("taken: %s", body)
		}
	}
	if _, err := b.f.ReadSmall(c.WantName, c.WantMax); err == nil {
		t.Fatal("a refused request wrote")
	}
	w := b.do("POST", "/api/capture/start", `{"iface":"eth1","secs":120,"host":"192.0.2.1","port":53,"proto":"udp"}`, true)
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	raw, _ := b.f.ReadSmall(c.WantName, c.WantMax)
	if got, err := c.ParseWant(raw); err != nil || got.Iface != "eth1" || got.Port != 53 || got.ID != "abababababababab" {
		t.Fatalf("%+v %v", got, err)
	}
	b.helper(c.StRunning)
	if w := b.do("POST", "/api/capture/start", `{"iface":"eth1","secs":5}`, true); issueCode(w) != "busy" {
		t.Fatalf("busy: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/capture/stop", `{}`, true); w.Code != 202 {
		t.Fatalf("stop %d", w.Code)
	}
	raw, _ = b.f.ReadSmall(c.WantName, c.WantMax)
	if got, _ := c.ParseWant(raw); got.Action != c.ActStop {
		t.Fatal("stop not written")
	}
}

// The file is handed out once by a POST with the password checked again, then deleted; no GET
// gives it; a wrong password gives nothing and keeps it.
func TestDownloadOnce(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.helper(c.StDone)
	if w := b.do("GET", "/api/capture/download", "", false); w.Code == 200 {
		t.Fatal("a GET must not download")
	}
	var v struct {
		File    bool `json:"file"`
		Capture struct {
			Classes map[string]c.Count `json:"classes"`
		} `json:"capture"`
	}
	_ = json.Unmarshal(b.do("GET", "/api/capture", "", false).Body.Bytes(), &v)
	if !v.File || v.Capture.Classes["udp"].Packets != 2 {
		t.Fatalf("view %+v", v)
	}
	if w := b.do("POST", "/api/capture/download", `{"current_password":"wrong"}`, true); w.Code == 200 || errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/capture/download", `{"current_password":"`+password+`"}`, false); w.Code == 200 {
		t.Fatal("no CSRF: downloaded")
	}
	w := b.do("POST", "/api/capture/download", `{"current_password":"`+password+`"}`, true)
	if w.Code != 200 || w.Body.String() != "pcapdata" || w.Header().Get("Content-Type") != server.DocPCAP ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %d %q %v", w.Code, w.Body, w.Header())
	}
	if _, ok := b.f.ModTime(c.PcapName); ok {
		t.Fatal("the file must be deleted after its download")
	}
	if w := b.do("POST", "/api/capture/download", `{"current_password":"`+password+`"}`, true); w.Code != 404 {
		t.Fatalf("second download: %d", w.Code)
	}
}

// A file not fetched is gone after an hour.
func TestFileExpires(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.helper(c.StDone)
	old := b.clk.Wall().Add(-c.Keep - time.Minute)
	if err := os.Chtimes(filepath.Join(b.f.Path, c.PcapName), old, old); err != nil {
		t.Fatal(err)
	}
	_ = b.do("GET", "/api/capture", "", false)
	if _, ok := b.f.ModTime(c.PcapName); ok {
		t.Fatal("a file of more than an hour must be deleted")
	}
}
