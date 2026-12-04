//go:build !router

package terms_test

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

	"nmb/internal/sysact"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	area "nmb/internal/web/api/terms"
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
	res    map[string]sysact.Result
	noHelp bool
	wrote  []string
	peer   string
	audits []string
	ookla  area.OoklaState
	failSt bool
	rtr    *rtrFake
	ooni   *ooniFake
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), peer: "127.0.0.1:40000", res: map[string]sysact.Result{}}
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
		OoklaState: func() area.OoklaState { return b.ookla },
		OoklaAccept: func(at time.Time) error {
			if b.failSt {
				return os.ErrPermission
			}
			b.ookla.Accepted, b.ookla.AcceptedAt = true, at
			return nil
		},
		OoklaWithdraw: func() error { b.ookla = area.OoklaState{}; return nil },
		RTR:           b.rtrDeps(),
		OONI:          b.ooniDeps(),
		Result: func(a string) (sysact.Result, error) {
			r, ok := b.res[a]
			if !ok {
				return r, os.ErrNotExist
			}
			return r, nil
		},
		Helper: func() bool { return !b.noHelp },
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

const ooklaOK = `{"personal_use":true,"licence":true,"privacy":true,"current_password":"` + password + `"}`

// TERMS: no session (not the owner) and a missing CSRF token are refused; nothing is recorded.
func TestOoklaOwnerAndCSRFOnly(t *testing.T) {
	b := newBed(t)
	for _, p := range []string{"/api/speed/terms/ookla/accept", "/api/speed/terms/ookla/install", "/api/speed/terms/ookla/withdraw"} {
		if w := b.do("POST", p, ooklaOK, true); w.Code < 400 {
			t.Fatalf("%s without a session: %d", p, w.Code)
		}
	}
	if w := b.do("GET", "/api/speed/terms", "", false); w.Code != 401 {
		t.Fatalf("state without a session: %d", w.Code)
	}
	b.signIn()
	if w := b.do("POST", "/api/speed/terms/ookla/accept", ooklaOK, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("without CSRF: %d %s", w.Code, w.Body)
	}
	if b.ookla.Accepted || len(b.audits) != 0 || len(b.wrote) != 0 {
		t.Fatalf("a refused request acted: %+v %v %v", b.ookla, b.audits, b.wrote)
	}
}

// TERMS: never accepted without every confirmation and the password; no default true.
func TestOoklaAcceptNeedsEveryPoint(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("GET", "/api/speed/terms", "", false); !strings.Contains(w.Body.String(), `"state":"not_accepted"`) {
		t.Fatalf("fresh state: %s", w.Body)
	}
	for _, body := range []string{
		`{"licence":true,"privacy":true,"current_password":"` + password + `"}`,
		`{"personal_use":false,"licence":true,"privacy":true,"current_password":"` + password + `"}`,
		`{"personal_use":"yes","licence":true,"privacy":true,"current_password":"` + password + `"}`,
		`{"personal_use":true,"licence":true,"privacy":true}`,
		strings.Replace(ooklaOK, password, "wrong", 1),
	} {
		if w := b.do("POST", "/api/speed/terms/ookla/accept", body, true); w.Code < 400 {
			t.Fatalf("accepted %s", body)
		}
	}
	if b.ookla.Accepted || len(b.audits) != 0 {
		t.Fatal("accepted without every point")
	}
	if w := b.do("POST", "/api/speed/terms/ookla/accept", ooklaOK, true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !b.ookla.Accepted || !b.ookla.AcceptedAt.Equal(b.clk.Wall()) || b.audits[0] != "web_ookla_accept:1.2.0" {
		t.Fatalf("%+v %v", b.ookla, b.audits)
	}
	w := b.do("GET", "/api/speed/terms", "", false)
	for _, s := range []string{`"state":"accepted"`, `"version":"1.2.0"`, `"eula":"https://www.speedtest.net/about/eula"`, `"accepted_at":"2026-12-03T09:0`} {
		if !strings.Contains(w.Body.String(), s) {
			t.Fatalf("no %s in %s", s, w.Body)
		}
	}
	b.failSt = true
	if w := b.do("POST", "/api/speed/terms/ookla/accept", ooklaOK, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("a failed store: %d %s", w.Code, w.Body)
	}
}

// TERMS: install needs the acceptance, the password and the helper; it writes only the fixed
// action, never the password.
func TestOoklaInstallAsksTheHelper(t *testing.T) {
	b := newBed(t)
	b.signIn()
	pwOnly := `{"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/speed/terms/ookla/install", pwOnly, true); errCode(w) != "terms_required" {
		t.Fatalf("install before accept: %d %s", w.Code, w.Body)
	}
	b.ookla.Accepted = true
	if w := b.do("POST", "/api/speed/terms/ookla/install", `{"current_password":"wrong"}`, true); w.Code == 202 {
		t.Fatal("wrong password")
	}
	b.noHelp = true
	if w := b.do("POST", "/api/speed/terms/ookla/install", pwOnly, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("no helper: %d %s", w.Code, w.Body)
	}
	b.noHelp = false
	if len(b.wrote) != 0 {
		t.Fatalf("a refused install wrote %v", b.wrote)
	}
	if w := b.do("POST", "/api/speed/terms/ookla/install", pwOnly, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, err := sysact.ParseWant([]byte(b.wrote[0]))
	if err != nil || got.Action != sysact.ActOoklaInstall || got.Unit != "" || strings.Contains(b.wrote[0], password) ||
		b.audits[0] != "web_ookla_install:1.2.0" {
		t.Fatalf("%+v %v %s %v", got, err, b.wrote[0], b.audits)
	}
	b.ookla.Installed, b.ookla.Running = true, true
	b.res[sysact.ActOoklaInstall] = sysact.Result{ID: got.ID, Action: sysact.ActOoklaInstall, Outcome: sysact.OutOK}
	if w := b.do("GET", "/api/speed/terms", "", false); !strings.Contains(w.Body.String(), `"state":"running"`) ||
		!strings.Contains(w.Body.String(), `"install":{"id":"`+got.ID) {
		t.Fatalf("%s", w.Body)
	}
}

// TERMS: withdraw needs the confirmation word and the password; the records go at once and the
// helper is asked to stop the service and remove the program.
func TestOoklaWithdraw(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.ookla = area.OoklaState{Accepted: true, Installed: true}
	ok := `{"confirm":"withdraw","current_password":"` + password + `"}`
	for _, body := range []string{`{"current_password":"` + password + `"}`, `{"confirm":"yes","current_password":"` + password + `"}`,
		strings.Replace(ok, password, "wrong", 1)} {
		if w := b.do("POST", "/api/speed/terms/ookla/withdraw", body, true); w.Code < 400 {
			t.Fatalf("accepted %s", body)
		}
	}
	if !b.ookla.Accepted {
		t.Fatal("withdrawn without confirmation")
	}
	if w := b.do("POST", "/api/speed/terms/ookla/withdraw", ok, true); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, _ := sysact.ParseWant([]byte(b.wrote[0]))
	if b.ookla.Accepted || got.Action != sysact.ActOoklaWithdraw || b.audits[0] != "web_ookla_withdraw:1.2.0" {
		t.Fatalf("%+v %+v %v", b.ookla, got, b.audits)
	}
	b.noHelp, b.ookla.Accepted = true, true
	if w := b.do("POST", "/api/speed/terms/ookla/withdraw", ok, true); w.Code != 200 || b.ookla.Accepted ||
		!strings.Contains(w.Body.String(), `"helper":"missing"`) {
		t.Fatalf("without the helper the records still go: %d %s", w.Code, w.Body)
	}
}
