//go:build !router

package backup_test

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
	"nmb/internal/web/api/backup"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
	"nmb/internal/web/ui"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
	keyA       = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	keyB       = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA="
	rootConf   = "[telegram]\ntoken = 123:secretvalue\n[iperf]\nduration = 10\n"
)

type bed struct {
	t         *testing.T
	clk       *fake.FakeClock
	srv       *server.Server
	overrides string
	written   []string
	ad        backup.AdblockPart
	wg        backup.WGPart
	wgDown    bool
	calls     []string
	audits    []string
	cookie    string
	csrf      string
	files     *memFiles
	erased    int
	ownLogin  int
	root      [][]string
	failFiles bool
}

func newBed(t *testing.T) *bed {
	b := &bed{files: &memFiles{m: map[string][]byte{}}, t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), overrides: "[iperf]\nstreams = 2\n",
		ad: backup.AdblockPart{On: true, Lists: []string{"stevenblack"}, Allow: []string{"ok.example"}, Deny: []string{}},
		wg: backup.WGPart{Enabled: true, Settings: backup.WGSettings{Port: 51820, Subnet4: "10.6.0.0/24", DNS: []string{}},
			Peers: []backup.WGPeer{{Name: "phone", PublicKey: keyA}}}}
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
	a, err := backup.New(b.deps())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) deps() backup.Deps {
	do := func(svc string) func(context.Context, backup.Op) (bool, string, error) {
		return func(_ context.Context, op backup.Op) (bool, string, error) {
			b.calls = append(b.calls, svc+" "+op.Verb+" "+op.State+op.Preset+op.Kind+" "+op.Name+" "+map[bool]string{true: "on"}[op.On])
			if op.Verb == "settings.set" {
				return false, "busy", nil
			}
			return true, "", nil
		}
	}
	return backup.Deps{Clock: b.clk,
		Config:         func() (string, error) { return rootConf, nil },
		Overrides:      func() (string, error) { return b.overrides, nil },
		CheckOverrides: func(s string) error { return map[bool]error{true: errors.New("refused")}[strings.Contains(s, "bad")] },
		WriteOverrides: func(s string) error { b.written = append(b.written, s); return nil },
		Adblock:        func(context.Context) (backup.AdblockPart, error) { return b.ad, nil },
		WG: func(context.Context) (backup.WGPart, error) {
			if b.wgDown {
				return backup.WGPart{}, errors.New("down")
			}
			return b.wg, nil
		},
		AdblockDo: do("adblock"), WGDo: do("wg"),
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) },
		Files: b.files, Reset: backup.Reset{EraseHistory: func() error { b.erased++; return nil },
			OwnLogin: func() error { b.ownLogin++; return nil },
			Root:     func(p []string) error { b.root = append(b.root, p); return nil }}}
}

func (b *bed) signIn() {
	a := b.do("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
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

func (b *bed) do(target, body string) *httptest.ResponseRecorder {
	return b.send("POST", target, body)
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

func errCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error.Code
}

func body(archive string, pw string) string {
	m := map[string]string{"archive": archive}
	if pw != "" {
		m["current_password"] = pw
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// The owner only; a plain export cuts root's secrets and carries no private key; secrets need
// the password and then keep root's file whole.
func TestExport(t *testing.T) {
	b := newBed(t)
	if w := b.do("/api/backup/export", `{}`); w.Code == 200 {
		t.Fatal("an export without a session")
	}
	b.signIn()
	w := b.do("/api/backup/export", `{}`)
	s := w.Body.String()
	if w.Code != 200 || strings.Contains(s, "secretvalue") || !strings.Contains(s, `"redacted":["telegram.token"]`) ||
		!strings.Contains(s, `"format":"nmb-settings"`) || !strings.Contains(s, keyA) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("plain: %d %s", w.Code, s)
	}
	if _, err := backup.Parse(w.Body.Bytes()); err != nil {
		t.Fatalf("own export not taken back: %v", err)
	}
	if w := b.do("/api/backup/export", `{"secrets":true,"current_password":"wrong"}`); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if w := b.do("/api/backup/export", `{"secrets":true,"current_password":"`+password+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "secretvalue") {
		t.Fatalf("secrets: %d %s", w.Code, w.Body)
	}
	if strings.Join(b.audits, " ") != "web_backup_exported:backup.export,plain web_backup_exported:backup.export,secrets" {
		t.Fatalf("%v", b.audits)
	}
}

func archive(t *testing.T, edit func(*backup.Archive)) string {
	conf, over := rootConf+"[web]\nactions = all\n", "[iperf]\nstreams = 4\n"
	a := backup.Archive{Format: backup.Format, Version: backup.Version, Config: &conf, Overrides: &over,
		Adblock: &backup.AdblockPart{On: false, Lists: []string{"oisd"}, Allow: []string{"ok.example"}, Deny: []string{"ads.example"}},
		WG: &backup.WGPart{Enabled: false, Settings: backup.WGSettings{Port: 51821, Subnet4: "10.6.0.0/24", DNS: []string{}},
			Peers: []backup.WGPeer{{Name: "phone", PublicKey: keyB}, {Name: "laptop", PublicKey: keyA}}}}
	if edit != nil {
		edit(&a)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The check is a dry run: the diff, nothing called. Root's file is shown, never applied, and
// its secrets are cut on both sides.
func TestCheck(t *testing.T) {
	b := newBed(t)
	b.signIn()
	w := b.do("/api/backup/check", body(archive(t, nil), ""))
	s := w.Body.String()
	if w.Code != 200 || len(b.calls)+len(b.written) != 0 || strings.Contains(s, "secretvalue") {
		t.Fatalf("%d %s %v", w.Code, s, b.calls)
	}
	var d backup.Diff
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	got := map[string]backup.Change{}
	for _, c := range d.Changes {
		got[c.Part+" "+c.Item] = c
	}
	for item, want := range map[string]string{
		"config web.actions": "false root_file", "overrides iperf.streams": "true ", "adblock state": "true ",
		"adblock list oisd": "true ", "adblock list stevenblack": "true ", "adblock deny ads.example": "true ",
		"wireguard settings": "true ", "wireguard server": "false never_stopped", "wireguard device laptop": "true ",
		"wireguard device phone": "false name_taken"} {
		c, ok := got[item]
		if !ok || (map[bool]string{true: "true", false: "false"}[c.Apply]+" "+c.Why) != want {
			t.Errorf("%s: %+v (%v)", item, c, ok)
		}
	}
	if len(d.Changes) != 10 {
		t.Fatalf("%d changes: %s", len(d.Changes), s)
	}
}

// Bad files are refused before anything else.
func TestCheckRefuses(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for name, a := range map[string]string{
		"not json":  "{x",
		"format":    strings.Replace(archive(t, nil), `"nmb-settings"`, `"other"`, 1),
		"version":   archive(t, func(a *backup.Archive) { a.Version = 2 }),
		"unknown":   strings.Replace(archive(t, nil), `"format"`, `"extra":1,"format"`, 1),
		"bad key":   archive(t, func(a *backup.Archive) { a.WG.Peers[0].PublicKey = "x" }),
		"bad name":  archive(t, func(a *backup.Archive) { a.Adblock.Deny = []string{"Bad Name"} }),
		"override":  archive(t, func(a *backup.Archive) { s := "bad"; a.Overrides = &s }),
		"control":   archive(t, func(a *backup.Archive) { s := "a\x00"; a.Config = &s }),
		"dup peers": archive(t, func(a *backup.Archive) { a.WG.Peers[1].Name = "phone" }),
	} {
		if w := b.do("/api/backup/check", body(a, "")); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// A restore needs the password; it writes the override once, calls the services, reports each
// result, never stops the server nor removes a device, and leaves a part the box cannot read.
func TestRestore(t *testing.T) {
	b := newBed(t)
	b.signIn()
	a := archive(t, nil)
	if w := b.do("/api/backup/restore", body(a, "wrong")); errCode(w) != server.CodeBadCredentials || len(b.calls) != 0 {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	b.wgDown = true
	w := b.do("/api/backup/restore", body(a, password))
	var d backup.Diff
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if w.Code != 200 || len(b.written) != 1 || b.written[0] != "[iperf]\nstreams = 4\n" || strings.Join(d.Missing, ",") != "wireguard" {
		t.Fatalf("%d %s %v", w.Code, w.Body, b.written)
	}
	if strings.Join(b.calls, "|") != "adblock set_state off  |adblock lists.set oisd  on|adblock lists.set stevenblack  |adblock rules.set deny ads.example on" {
		t.Fatalf("%q", b.calls)
	}
	b.wgDown, b.calls = false, nil
	b.ad = backup.AdblockPart{On: false, Lists: []string{"oisd"}, Allow: []string{"ok.example"}, Deny: []string{"ads.example"}}
	w = b.do("/api/backup/restore", body(a, password))
	s := w.Body.String()
	if strings.Join(b.calls, "|") != "wg settings.set   |wg peer.add  laptop " || !strings.Contains(s, `"result":"busy"`) {
		t.Fatalf("%q %s", b.calls, s)
	}
	if last := b.audits[len(b.audits)-1]; !strings.HasPrefix(last, "web_backup_restored:backup.restore") || strings.Contains(last, "secret") {
		t.Fatalf("%v", b.audits)
	}
}
