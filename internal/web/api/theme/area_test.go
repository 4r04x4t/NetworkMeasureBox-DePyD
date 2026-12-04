//go:build !router

package theme_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/addons/check"
	"nmb/internal/addons/format"
	"nmb/internal/addons/builtin"
	"nmb/internal/addons/store"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/api/theme"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const password = "correct horse battery"

type procChecker struct{}

func (procChecker) Check(_ context.Context, kind format.Kind, file []byte) (format.Result, error) {
	var out bytes.Buffer
	check.Run(bytes.NewReader(append(check.Request(kind, len(file)), file...)), &out)
	r, err := format.ReadVerdict(kind, out.Bytes())
	if err != nil {
		return r, store.ErrCheckFailed
	}
	return r, nil
}

type memFiles struct{ b []byte }

func (m *memFiles) Read() ([]byte, error) { return m.b, nil }
func (m *memFiles) Write(b []byte) error  { m.b = append([]byte(nil), b...); return nil }

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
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
	pkgs, err := builtin.Themes()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(store.Deps{Files: &memFiles{}, Checker: procChecker{}, Clock: b.clk, BuiltIns: pkgs})
	if err != nil {
		t.Fatal(err)
	}
	a, err := theme.New(st, nil)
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

func navy(t *testing.T) []byte {
	f, err := os.ReadFile("../../../../addons/theme/navy.json")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRoutesOwnerOnly(t *testing.T) {
	b := newBed(t)
	for _, r := range [][2]string{{"GET", "/api/theme"}, {"GET", "/api/theme/active"}, {"POST", "/api/theme/select"}, {"GET", "/api/theme/offer.css?offer=" + strings.Repeat("a", 32)},
		{"POST", "/api/theme/offer"}, {"POST", "/api/theme/install"}, {"POST", "/api/theme/remove"}} {
		if w := b.send(r[0], r[1], `{}`); w.Code != 401 && w.Code != 403 {
			t.Errorf("%s %s without a session: %d", r[0], r[1], w.Code)
		}
	}
	b.signIn()
	b.csrf = "x"
	if w := b.send("POST", "/api/theme/select", `{"id":"amoled"}`); w.Code != 403 {
		t.Errorf("select without the CSRF token: %d", w.Code)
	}
}

func TestUploadInstallSelect(t *testing.T) {
	b := newBed(t)
	b.signIn()
	enc := base64.StdEncoding.EncodeToString(navy(t))
	w := b.send("POST", "/api/theme/offer", `{"file":"`+enc+`"}`)
	var o struct {
		Offer  string `json:"offer"`
		Signed bool   `json:"signed"`
		Colors map[string]string
	}
	if json.Unmarshal(w.Body.Bytes(), &o) != nil || w.Code != 200 || len(o.Offer) != 32 || o.Signed || o.Colors["bg"] != "#0b101b" {
		t.Fatalf("offer: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/theme/install", `{"offer":"`+o.Offer+`","confirm":"YES"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "unsigned_needs_trust") {
		t.Fatalf("unsigned without trust: %d %s", w.Code, w.Body)
	}
	if w := b.send("POST", "/api/theme/install", `{"offer":"`+o.Offer+`","confirm":"YES","trust":true}`); w.Code != 200 {
		t.Fatalf("install: %d %s", w.Code, w.Body)
	}
	if w := b.send("GET", "/api/theme/active", ""); !strings.Contains(w.Body.String(), `"id":"amoled"`) {
		t.Fatalf("an install chose: %s", w.Body)
	}
	if w := b.send("POST", "/api/theme/select", `{"id":"navy"}`); w.Code != 200 {
		t.Fatalf("select: %d %s", w.Code, w.Body)
	}
	if w := b.send("GET", "/api/theme/active", ""); !strings.Contains(w.Body.String(), `"scheme":"dark"`) || !strings.Contains(w.Body.String(), `"accent":"#38bdf8"`) {
		t.Fatalf("active: %s", w.Body)
	}
	if w := b.send("GET", "/api/theme", ""); !strings.Contains(w.Body.String(), `"state":"in_use"`) || !strings.Contains(w.Body.String(), `"licence":"MIT"`) {
		t.Fatalf("list: %s", w.Body)
	}
	if w := b.send("POST", "/api/theme/select", `{"id":"teal-slate"}`); w.Code != 400 {
		t.Fatalf("select of a theme not installed: %d", w.Code)
	}
	if w := b.send("POST", "/api/theme/remove", `{"id":"navy","confirm":"YES"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"unchosen":true`) {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
}

// A refused file answers codes and offsets; no byte of the file is in the answer.
func TestIssuesCarryNoFileBytes(t *testing.T) {
	b := newBed(t)
	b.signIn()
	file := bytes.Replace(navy(t), []byte(`"format"`), []byte(`"<img src=x onerror=alert(1)>": 1, "format"`), 1)
	w := b.send("POST", "/api/theme/offer", `{"file":"`+base64.StdEncoding.EncodeToString(file)+`"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"unknown_member"`) || strings.Contains(w.Body.String(), "img") ||
		!strings.Contains(w.Body.String(), `"field":"file[`) {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	// TestBytesReachChildUnparsed: a JSON escape in the file reaches the checker as it is
	esc := bytes.Replace(navy(t), []byte(`"Navy"`), []byte(`"N\u0061vy"`), 1)
	if w := b.send("POST", "/api/theme/offer", `{"file":"`+base64.StdEncoding.EncodeToString(esc)+`"}`); !strings.Contains(w.Body.String(), `"code":"backslash"`) {
		t.Fatalf("escape: %s", w.Body)
	}
	for _, bad := range []string{`{"file":"!!"}`, `{"file":"` + strings.Repeat("A", 2800) + `"}`, `{"file":"QQ==","sig":"QQ=="}`} {
		if w := b.send("POST", "/api/theme/offer", bad); w.Code != 400 {
			t.Errorf("%.30s: %d", bad, w.Code)
		}
	}
}

// TestCSSExact and TestStylesheetAnswer: the sheet is built from the token names in table order;
// empty for the built-in look; owner only.
func TestStylesheetAnswer(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/theme/active.css", ""); w.Code != 401 {
		t.Fatalf("sheet without a session: %d", w.Code)
	}
	b.signIn()
	if w := b.send("GET", "/api/theme/active.css?v=1", ""); w.Code != 200 || w.Body.Len() != 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("built-in look: %d %q %s", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	r := format.CheckTheme(navy(t))
	want := ":root{"
	for i, n := range format.TokenNames() {
		want += "--nmb-" + n + ":" + r.Theme.Colors[i].Hex() + ";"
	}
	want += "color-scheme:dark}\n"
	if got := string(theme.Sheet(&r.Theme)); got != want || !strings.Contains(got, "--nmb-surface_alt:#111827;") {
		t.Fatalf("sheet %q", got)
	}
}

// A theme package (P-09t): manifest and style sheet through the checker; the active answer names
// the layout, the sheet carries the canonical style sheet under the document policy.
func TestPackageUploadAndSheet(t *testing.T) {
	b := newBed(t)
	b.signIn()
	manifest := strings.Replace(strings.Replace(string(navy(t)), `"nmb-theme/1"`, `"nmb-theme/2"`, 1), `"tokens": 1`, `"tokens": 1, "layout": "top", "density": "compact"`, 1)
	manifest = strings.TrimRight(manifest, "\n")
	sheet := strings.Repeat(".card { border-radius: 0 }\n", 700)
	pkg := manifest + format.CSSSeparator + sheet
	w := b.send("POST", "/api/theme/offer", `{"file":"`+base64.StdEncoding.EncodeToString([]byte(pkg))+`"}`)
	var o struct {
		Offer string `json:"offer"`
	}
	if json.Unmarshal(w.Body.Bytes(), &o) != nil || w.Code != 200 {
		t.Fatalf("offer of a %d-byte package: %d %s", len(pkg), w.Code, w.Body)
	}
	if w := b.send("GET", "/api/theme/offer.css?offer="+o.Offer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), ".card{border-radius: 0}") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("preview: %d %s", w.Code, w.Header())
	}
	for _, h := range []string{strings.Repeat("0", 32), "../../etc", strings.ToUpper(o.Offer)} {
		if w := b.send("GET", "/api/theme/offer.css?offer="+h, ""); w.Code == 200 {
			t.Fatalf("preview of %q: %d", h, w.Code)
		}
	}
	for _, rq := range [][2]string{{"/api/theme/install", `{"offer":"` + o.Offer + `","confirm":"YES","trust":true}`}, {"/api/theme/select", `{"id":"navy"}`}} {
		if w := b.send("POST", rq[0], rq[1]); w.Code != 200 {
			t.Fatalf("%s: %d %s", rq[0], w.Code, w.Body)
		}
	}
	if w := b.send("GET", "/api/theme/active", ""); !strings.Contains(w.Body.String(), `"layout":"top"`) || !strings.Contains(w.Body.String(), `"density":"compact"`) {
		t.Fatalf("active: %s", w.Body)
	}
	w = b.send("GET", "/api/theme/active.css?v=2", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), ".card{border-radius: 0}\n") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("sheet: %d %q", w.Code, w.Header())
	}
	hostile := manifest + format.CSSSeparator + "@import 'SECRET-MARK';"
	w = b.send("POST", "/api/theme/offer", `{"file":"`+base64.StdEncoding.EncodeToString([]byte(hostile))+`"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "css_at_rule") || strings.Contains(w.Body.String(), "SECRET") {
		t.Fatalf("hostile package: %d %s", w.Code, w.Body)
	}
}

// The built-in packages (P-09t slice 2): listed, choosable, served, never removable; the default
// stays the AMOLED look until one is chosen.
func TestBuiltInPackages(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.send("GET", "/api/theme", ""); !strings.Contains(w.Body.String(), `"id":"classic-router"`) || !strings.Contains(w.Body.String(), `"state":"builtin"`) ||
		!strings.Contains(w.Body.String(), `"effective":"amoled"`) {
		t.Fatalf("list: %s", w.Body)
	}
	if w := b.send("POST", "/api/theme/select", `{"id":"gaming-router"}`); w.Code != 200 {
		t.Fatalf("select: %d %s", w.Code, w.Body)
	}
	if w := b.send("GET", "/api/theme/active", ""); !strings.Contains(w.Body.String(), `"layout":"top"`) || !strings.Contains(w.Body.String(), `"icons":"solid"`) {
		t.Fatalf("active: %s", w.Body)
	}
	if w := b.send("GET", "/api/theme/active.css?v=1", ""); !strings.Contains(w.Body.String(), "polygon(0 0,calc(100% - 16px) 0") {
		t.Fatalf("sheet: %s", w.Body)
	}
	if w := b.send("POST", "/api/theme/remove", `{"id":"gaming-router","confirm":"YES"}`); w.Code == 200 {
		t.Fatal("a built-in package was removed")
	}
	if w := b.send("POST", "/api/theme/select", `{"id":"amoled"}`); w.Code != 200 {
		t.Fatalf("back to the default: %d", w.Code)
	}
}
