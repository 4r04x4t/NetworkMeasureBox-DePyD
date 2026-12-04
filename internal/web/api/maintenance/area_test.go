//go:build !router

package maintenance_test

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

	m "nmb/internal/maint"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/maintenance"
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
	st     m.Status
	stErr  error
	wrote  []string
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
	a, err := area.New(area.Deps{
		Status: func() (m.Status, error) { s := b.st; s.Checked = b.clk.Wall().Unix(); return s, b.stErr },
		Write:  func(p []byte) error { b.wrote = append(b.wrote, string(p)); return nil },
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

const yes = `,"confirm":"YES"`

// Owner only; a restart outside the list, a sysctl key outside the list or a value outside its
// range writes nothing; good requests write one closed request with a random id.
func TestRequests(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/system/maintenance", "", false); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
	b.signIn()
	for _, body := range []string{
		`{"unit":"nmbd.service"` + yes + `}`, `{"unit":"ssh.service"` + yes + `}`, `{"unit":"nmb-bot.service"}`,
	} {
		if w := b.do("POST", "/api/system/maintenance/restart", body, true); w.Code < 400 {
			t.Fatalf("taken: %s", body)
		}
	}
	for _, body := range []string{
		`{"values":["kernel.modprobe=/tmp/x"]` + yes + `}`, `{"values":["net.core.rmem_max=1"]` + yes + `}`,
		`{"values":["net.core.rmem_max=33554432","net.core.rmem_max=16777216"]` + yes + `}`,
	} {
		if w := b.do("POST", "/api/system/maintenance/sysctl", body, true); w.Code < 400 {
			t.Fatalf("taken: %s", body)
		}
	}
	if len(b.wrote) != 0 {
		t.Fatalf("a refused request wrote: %v", b.wrote)
	}
	ok := []struct{ path, body, action string }{
		{"/restart", `{"unit":"nmb-bot.service"` + yes + `}`, m.ActRestart},
		{"/sysctl", `{"values":["net.core.rmem_max=33554432","net.core.default_qdisc=fq"]` + yes + `}`, m.ActSysctlApply},
		{"/sysctl_revert", `{"confirm":"YES"}`, m.ActSysctlRevert},
		{"/audit", `{}`, m.ActAudit},
	}
	for i, c := range ok {
		w := b.do("POST", "/api/system/maintenance"+c.path, c.body, true)
		if w.Code != 202 || len(b.wrote) != i+1 {
			t.Fatalf("%s: %d %s", c.path, w.Code, w.Body)
		}
		got, err := m.ParseWant([]byte(b.wrote[i]))
		if err != nil || got.Action != c.action || got.ID != "abababababababab" {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if len(b.audits) != 4 {
		t.Fatalf("%v", b.audits)
	}
}

func TestGetHelperState(t *testing.T) {
	b := newBed(t)
	b.signIn()
	w := b.do("GET", "/api/system/maintenance", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"helper":"ok"`) || !strings.Contains(w.Body.String(), `"proposed"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.stErr = os.ErrNotExist
	if w := b.do("GET", "/api/system/maintenance", "", false); !strings.Contains(w.Body.String(), `"helper":"missing"`) {
		t.Fatalf("%s", w.Body)
	}
}

// HEAL slice 3: the restore of a settings file of the fixed list and the automatic tier 1's
// policy are requests of the closed form (by "web", audited with their target); a file outside
// the list, a path, numbers outside their bounds or no confirm write nothing.
func TestHealRequests(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for path, bodies := range map[string][]string{
		"/settings_restore": {`{"file":"../nmb.conf"` + yes + `}`, `{"file":"/etc/nmb/nmb.conf"` + yes + `}`, `{"file":"web-login"` + yes + `}`,
			`{"file":"bot-settings.conf"}`},
		"/auto": {`{"on":true,"failures":1,"minutes":10` + yes + `}`, `{"on":true,"failures":3,"minutes":4` + yes + `}`,
			`{"on":true,"failures":3,"minutes":1441` + yes + `}`, `{"on":"yes","failures":3,"minutes":10` + yes + `}`, `{"on":true,"failures":3,"minutes":10}`},
	} {
		for _, body := range bodies {
			if w := b.do("POST", "/api/system/maintenance"+path, body, true); w.Code < 400 {
				t.Fatalf("taken: %s %s", path, body)
			}
		}
	}
	if len(b.wrote) != 0 {
		t.Fatalf("a refused request wrote: %v", b.wrote)
	}
	if w := b.do("POST", "/api/system/maintenance/settings_restore", `{"file":"box-settings.conf"`+yes+`}`, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/system/maintenance/auto", `{"on":true,"failures":3,"minutes":10`+yes+`}`, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r, err := m.ParseWant([]byte(b.wrote[0]))
	if err != nil || r.Action != m.ActSettingsRestore || r.File != "box-settings.conf" || r.By != m.ByWeb {
		t.Fatalf("%+v %v", r, err)
	}
	p, err := m.ParseWant([]byte(b.wrote[1]))
	if err != nil || p.Auto == nil || *p.Auto != (m.Policy{On: true, Failures: 3, Minutes: 10}) {
		t.Fatalf("%+v %v", p, err)
	}
	if b.audits[0] != "web_maintenance_request:settings_restore,box-settings.conf" {
		t.Fatalf("%v", b.audits)
	}
}

// The page's audit is the self test's lines over the helper's status, the heal lines included.
func TestGetAuditLines(t *testing.T) {
	b := newBed(t)
	b.st = m.Status{Services: []m.Service{{Unit: "nmb-bot.service", Loaded: true, Active: "failed"}}, DNS: "ok",
		Heal: &m.Heal{Settings: []m.Setting{{File: "box-settings.conf", State: m.SetBroken}}, Rollback: m.RollNoPrevious}}
	b.signIn()
	var v struct {
		Audit []m.Line `json:"audit"`
		Files []string `json:"files"`
	}
	w := b.do("GET", "/api/system/maintenance", "", false)
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"service nmb-bot.service": m.Fail, "settings box-settings.conf": m.Fail, "nmbd_rollback": m.Fail, "dns": m.Pass}
	for _, l := range v.Audit {
		if w, ok := want[l.Name]; ok && w == l.Verdict {
			delete(want, l.Name)
		}
	}
	if len(want) != 0 || len(v.Files) != 2 {
		t.Fatalf("missing %v in %+v", want, v)
	}
}
