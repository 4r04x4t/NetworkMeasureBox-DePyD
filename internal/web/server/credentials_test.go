//go:build !router

package server_test

import (
	"encoding/json"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"nmb/internal/config/value"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
)

// Package S-01h (brief docs/briefs/S-01h.md section 5): the factory login admin/admin, the gate
// of a must-change session, sys.credentials and its alias.

const newPassword = "a brand new password"

// defaultBed is a bed in state default: neither login file exists.
func defaultBed(t *testing.T, edit func(*server.Config), routes ...server.Route) *bed {
	t.Helper()
	b := newBed(t, edit, routes...)
	if err := os.Remove(b.loginPath); err != nil {
		t.Fatal(err)
	}
	return b
}

// signInAs logs in with pw from req r's addresses and returns the session.
func (b *bed) signInAs(r req, pw string) (session, answer) {
	b.t.Helper()
	b.clk.Advance(time.Second)
	r.method, r.target = "POST", "/api/auth/login"
	r.body = `{"username":"admin","password":"` + pw + `"}`
	a := b.do(r)
	if a.status != 200 {
		return session{}, a
	}
	return sessionOf(b.t, a), a
}

func sessionOf(t *testing.T, a answer) session {
	t.Helper()
	var out struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(a.body, &out); err != nil {
		t.Fatal(err)
	}
	value, _, _ := strings.Cut(strings.TrimPrefix(a.header.Get("Set-Cookie"), "nmb_sid="), ";")
	if len(value) != 43 || len(out.CSRF) != 43 {
		t.Fatalf("cookie %q, csrf %q", value, out.CSRF)
	}
	return session{cookie: value, csrf: out.CSRF}
}

func (b *bed) signInDefault() session {
	b.t.Helper()
	s, a := b.signInAs(req{}, "admin")
	if a.status != 200 {
		b.t.Fatalf("default login: %d %s", a.status, a.body)
	}
	return s
}

func credBody(current, user, next string) string {
	return `{"current_password":"` + current + `","username":"` + user + `","password":"` + next + `"}`
}

func (b *bed) changePassword(s session, body string) answer {
	b.t.Helper()
	b.clk.Advance(time.Second)
	return b.post("/api/system/credentials", body, s.headers()...)
}

// TestDefaultOnlyPrivatePeer (D5(a)): which peers take the default on a trusted network.
func TestDefaultOnlyPrivatePeer(t *testing.T) {
	ifaces := map[string]string{"203.0.113.1": "tailscale0", "203.0.113.2": "eth1", "203.0.113.3": "wg0"}
	b := defaultBed(t, func(c *server.Config) {
		c.Trust = trustEverything
		c.Interface = func(local netip.AddrPort) (string, bool) {
			name := ifaces[local.Addr().String()]
			return name, name == "wg0"
		}
	})
	type peerCase struct {
		peer, local string
		ok          bool
	}
	cases := []peerCase{
		{"127.0.0.1", "203.0.113.2", true}, {"::1", "203.0.113.2", true}, {"10.1.2.3", "203.0.113.2", true},
		{"172.16.0.9", "203.0.113.2", true}, {"172.31.255.1", "203.0.113.2", true}, {"192.168.0.9", "203.0.113.2", true},
		{"fc00::9", "203.0.113.2", true}, {"fd12::1", "203.0.113.2", true}, {"fe80::1", "203.0.113.2", true},
		{"::ffff:192.168.1.5", "203.0.113.2", true}, {"::ffff:10.0.0.1", "203.0.113.2", true},
		{"100.64.0.0", "203.0.113.1", true}, {"100.127.255.255", "203.0.113.1", true}, {"::ffff:100.64.0.1", "203.0.113.1", true},
		{"100.64.0.1", "203.0.113.3", true},  // listed in trusted_interfaces
		{"100.64.0.1", "203.0.113.2", false}, // eth1: neither tailscale* nor listed
		{"100.63.255.255", "203.0.113.1", false}, {"100.128.0.0", "203.0.113.1", false}, {"192.0.2.1", "203.0.113.2", false},
		{"::ffff:192.0.2.1", "203.0.113.2", false}, {"2001:db8::1", "203.0.113.2", false}, {"198.51.100.9", "203.0.113.1", false},
	}
	for i, c := range cases {
		failed := b.login.Stats().Failed
		remote := netip.AddrPortFrom(netip.MustParseAddr(c.peer), uint16(1000+i)).String() // #nosec G115 -- small test index
		r := req{local: c.local + ":80", remote: remote, host: c.local}
		_, a := b.signInAs(r, "admin")
		if c.ok {
			want(t, c.peer+" via "+c.local, a, 200, "")
			continue
		}
		want(t, c.peer+" via "+c.local, a, 401, server.CodeBadCredentials)
		if b.login.Stats().Failed != failed+1 {
			t.Fatalf("%s: the refused default was not counted", c.peer)
		}
		b.clk.Advance(time.Minute) // keep the global pause away
	}
}

// TestCGNATNeedsTailscaleInterface (D5(a), RFC 6598): 100.64/10 on a trusted interface that is
// neither tailscale* nor listed is refused; the address alone never counts.
func TestCGNATNeedsTailscaleInterface(t *testing.T) {
	for _, c := range []struct {
		iface  string
		listed bool
		ok     bool
	}{{"eth0", false, false}, {"", false, false}, {"tailscale0", false, true}, {"tailscale1", false, true}, {"eth0", true, true},
		{"xtailscale0", false, false}} {
		if got := server.DefaultPeer(netip.MustParseAddr("100.64.0.1"), c.iface, c.listed); got != c.ok {
			t.Errorf("%q listed %v: %v", c.iface, c.listed, got)
		}
	}
	b := defaultBed(t, func(c *server.Config) {
		c.Trust = trustEverything
		c.Interface = func(netip.AddrPort) (string, bool) { return "eth0", false }
	})
	_, a := b.signInAs(req{local: "203.0.113.2:80", remote: "100.64.0.1:5000", host: "203.0.113.2"}, "admin")
	want(t, "CGNAT on eth0", a, 401, server.CodeBadCredentials)
	nilIface := defaultBed(t, func(c *server.Config) { c.Trust = trustEverything })
	_, a = nilIface.signInAs(req{local: "203.0.113.2:80", remote: "100.64.0.1:5000", host: "203.0.113.2"}, "admin")
	want(t, "CGNAT without an interface source", a, 401, server.CodeBadCredentials)
}

// TestDefaultRefusedUntrustedNetwork (D5(a)): on a network that is not trusted the default is
// never taken, even while the first start lets the login route through.
func TestDefaultRefusedUntrustedNetwork(t *testing.T) {
	b := defaultBed(t, func(c *server.Config) { c.Trust = trustOf })
	far := req{local: untrusted, remote: "192.168.1.9:5", host: "192.0.2.1"}
	_, a := b.signInAs(far, "admin")
	want(t, "untrusted network", a, 403, server.CodeUntrustedNetwork)
	b.first.Store(true)
	_, a = b.signInAs(far, "admin")
	want(t, "untrusted network, first start open", a, 401, server.CodeBadCredentials)
}

// TestInterfaceTrust: Trust and Interface come from one table (re-check note on D5(a)).
func TestInterfaceTrust(t *testing.T) {
	it := server.InterfaceTrust{Listed: []string{"br-lan", "tailscale0"}, Lookup: func(a netip.Addr) (string, bool) {
		n, ok := map[string]string{"192.0.2.10": "br-lan", "198.51.100.10": "tailscale0", "203.0.113.40": "wan"}[a.String()]
		return n, ok
	}}
	for _, c := range []struct {
		local  string
		trust  server.Network
		name   string
		listed bool
	}{{"127.0.0.1:80", server.NetTrusted, "", false}, {"192.0.2.10:80", server.NetTrusted, "br-lan", true},
		{"198.51.100.10:80", server.NetTrusted, "tailscale0", true}, {"203.0.113.40:80", server.NetUntrusted, "wan", false},
		{"198.51.100.99:80", server.NetUnknown, "", false}, {"[fe80::1%br-lan]:80", server.NetTrusted, "br-lan", true},
		{"[::ffff:192.0.2.10]:80", server.NetTrusted, "br-lan", true}} {
		ap := netip.MustParseAddrPort(c.local)
		name, listed := it.Interface(ap)
		if it.Trust(ap) != c.trust || name != c.name || listed != c.listed {
			t.Errorf("%s: trust %v name %q listed %v", c.local, it.Trust(ap), name, listed)
		}
	}
}

// TestMustChangeGate (D4): the whole table is walked with a must-change session.
func TestMustChangeGate(t *testing.T) {
	e := &echo{}
	b := defaultBed(t, nil,
		e.route("test.owner", "GET", "/api/test/owner", server.RoleOwner, server.RateRead),
		e.route("test.setlang", "POST", "/api/test/lang", server.RoleOwner, server.RateAction),
		e.route("test.results", "GET", "/api/test/results", server.RolePublic, server.RatePublic),
		e.route("test.setup", "GET", "/api/test/setup", server.RoleFirstStart, server.RateRead),
		e.route("test.setup.set", "POST", "/api/test/setup", server.RoleFirstStart, server.RateAction),
		e.route("test.item", "GET", "/api/test/items/{id}", server.RoleOwner, server.RateRead),
		e.route("test.open", "GET", "/api/test/open", server.RoleAnyone, server.RateRead))
	s := b.signInDefault()
	own := map[string]bool{"page.shell": true, "asset": true, "auth.login": true, "auth.session": true, "auth.logout": true,
		"health": true, "sys.credentials": true, "sys.credentials.alias": true}
	for _, rt := range b.srv.Routes() {
		if own[rt.ID] {
			continue
		}
		b.clk.Advance(time.Second)
		a := b.do(req{method: rt.Method, target: target(rt.Pattern), headers: s.headers()})
		if rt.Role == server.RoleAnyone {
			want(t, rt.ID, a, 200, "")
			if m := sessionState(t, a); m["session"] != false {
				t.Fatalf("%s saw the must-change session", rt.ID)
			}
			continue
		}
		want(t, rt.ID, a, 403, server.CodePasswordChangeRequired)
	}
	if e.runs.Load() != 1 {
		t.Fatalf("%d gated handlers ran", e.runs.Load())
	}
	if m := sessionState(t, b.get("/api/auth/session", s.headers()...)); m["authenticated"] != true || m["must_change_password"] != true {
		t.Fatalf("auth.session: %v", m)
	}
	want(t, "health", b.get("/api/health", s.headers()...), 200, "")
	want(t, "shell", b.get("/", s.headers()...), 200, "")
	want(t, "credentials", b.changePassword(s, credBody("admin", "admin", newPassword)), 200, "")
}

// TestNewRouteGatedByDefault (D4): a route of another area cannot open itself to a
// must-change session, and one registered without the mark is gated.
func TestNewRouteGatedByDefault(t *testing.T) {
	e := &echo{}
	b := defaultBed(t, nil, e.route("test.new", "GET", "/api/test/new", server.RoleOwner, server.RateRead))
	rt := e.route("test.open2", "GET", "/api/test/open2", server.RoleOwner, server.RateRead)
	rt.AllowMustChange = true
	fresh, err := server.New(server.Config{Clock: b.clk, UI: loadUI(t), Auth: b.login, Health: func() string { return "ok" },
		Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.Register(rt); err == nil {
		t.Fatal("a route of another area opened itself to must-change sessions")
	}
	s := b.signInDefault()
	want(t, "new route", b.get("/api/test/new", s.headers()...), 403, server.CodePasswordChangeRequired)
}

// TestMustChangePublicResults (D13).
func TestMustChangePublicResults(t *testing.T) {
	e := &echo{}
	b := defaultBed(t, nil, e.route("test.results", "GET", "/api/test/results", server.RolePublic, server.RatePublic))
	s := b.signInDefault()
	want(t, "public off", b.get("/api/test/results", s.headers()...), 403, server.CodePasswordChangeRequired)
	b.public.Store(true)
	a := b.get("/api/test/results", s.headers()...)
	if m := sessionState(t, a); m["session"] != false {
		t.Fatalf("public view with the session: %v", m)
	}
}

// TestSessionAnswerMustChange: login and auth.session carry must_change_password.
func TestSessionAnswerMustChange(t *testing.T) {
	b := defaultBed(t, nil)
	s, a := b.signInAs(req{}, "admin")
	if m := sessionState(t, a); m["must_change_password"] != true {
		t.Fatalf("default login: %v", m)
	}
	if m := sessionState(t, b.get("/api/auth/session", s.headers()...)); m["must_change_password"] != true {
		t.Fatalf("default session: %v", m)
	}
	r := newBed(t, nil)
	s, a = r.signInAs(req{}, password)
	if m := sessionState(t, a); m["must_change_password"] != false {
		t.Fatalf("root's password login: %v", m)
	}
	if m := sessionState(t, r.get("/api/auth/session", s.headers()...)); m["must_change_password"] != false {
		t.Fatalf("root's password session: %v", m)
	}
}

// TestCredentialsBody: the body's rules on both addresses; no refusal carries a password.
func TestCredentialsBody(t *testing.T) {
	b := defaultBed(t, nil)
	s := b.signInDefault()
	long := strings.Repeat("p", 129)
	cases := []struct{ body, code, field string }{
		{`{"username":"admin","password":"` + newPassword + `"}`, server.CodeMissingField, "current_password"},
		{`{"current_password":"admin","username":"admin"}`, server.CodeMissingField, "password"},
		{`{"current_password":"admin","password":"` + newPassword + `"}`, server.CodeMissingField, "username"},
		{credBody("admin", "admin", "short1"), server.CodeLength, "password"},
		{credBody("admin", "admin", long), server.CodeLength, "password"},
		{credBody("admin", "admin", `tab\there is bad`), server.CodeControlChar, "password"},
		{credBody("admin", "admin", "NetworkMeasureBox123"), server.CodeWeak, "password"},
		{credBody("admin", "admin", "admin"), server.CodeWeak, "password"},
		{credBody("same password 1", "admin", "same password 1"), server.CodeSame, "password"},
		{credBody("admin", "root", newPassword), server.CodeNotAllowed, "username"},
		{credBody("admin", "admin", newPassword) + `x`, server.CodeInvalidJSON, ""},
	}
	for _, path := range []string{"/api/system/credentials", "/api/credentials"} {
		for _, c := range cases {
			b.clk.Advance(time.Second)
			a := b.post(path, c.body, s.headers()...)
			want(t, path+" "+c.body, a, 400, c.code)
			if e := a.errorOf(t); c.field != "" && (len(e.Issues) == 0 || e.Issues[0].Field != c.field) {
				t.Fatalf("%s: issues %+v", c.body, e.Issues)
			}
			noPasswordIn(t, a.body)
		}
	}
	if b.login.Stats().Failed != 0 {
		t.Fatal("a refused body counted as a login failure")
	}
	want(t, "alias works", b.post("/api/credentials", credBody("admin", "admin", newPassword), s.headers()...), 200, "")
}

// noPasswordIn fails when a refusal carries one of TestCredentialsBody's passwords.
func noPasswordIn(t *testing.T, body []byte) {
	t.Helper()
	for _, secret := range []string{newPassword, "same password 1", "short1", "NetworkMeasureBox123"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("a refusal carries a password: %s", body)
		}
	}
}

// TestCredentialsWrongCurrentCounts (F-04e T-AUTH-2).
func TestCredentialsWrongCurrentCounts(t *testing.T) {
	b := defaultBed(t, nil)
	s := b.signInDefault()
	want(t, "wrong current", b.changePassword(s, credBody("not admin", "admin", newPassword)), 401, server.CodeBadCredentials)
	if b.login.Stats().Failed != 1 || b.login.Source() != login.SourceDefault {
		t.Fatalf("failures %d, source %s", b.login.Stats().Failed, b.login.Source())
	}
}

// TestCredentialsLocked: three wrong currents lock the source like logins do.
func TestCredentialsLocked(t *testing.T) {
	b := defaultBed(t, nil)
	s := b.signInDefault()
	for i := range 3 {
		want(t, "wrong "+strconv.Itoa(i), b.changePassword(s, credBody("wrong "+strconv.Itoa(i), "admin", newPassword)), 401, server.CodeBadCredentials)
	}
	a := b.changePassword(s, credBody("admin", "admin", newPassword))
	want(t, "locked", a, 429, server.CodeLoginLocked)
	if a.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}

// TestCredentialsWritesOwnFileHTTP (D1) through the route.
func TestCredentialsWritesOwnFileHTTP(t *testing.T) {
	b := defaultBed(t, nil)
	s := b.signInDefault()
	want(t, "change", b.changePassword(s, credBody("admin", "admin", newPassword)), 200, "")
	st, err := os.Lstat(b.ownPath)
	if err != nil || st.Mode().Perm() != 0o600 || !st.Mode().IsRegular() {
		t.Fatalf("own file %v %v", st, err)
	}
	if _, err := os.Lstat(b.loginPath); !os.IsNotExist(err) {
		t.Fatal("root's file was written")
	}
}

// TestCredentialsWriteFailKeepsDefaultHTTP: a write failure is 503 and changes nothing.
func TestCredentialsWriteFailKeepsDefaultHTTP(t *testing.T) {
	b := defaultBed(t, nil)
	s := b.signInDefault()
	dir := b.ownPath[:strings.LastIndexByte(b.ownPath, '/')]
	if err := os.Chmod(dir, 0o500); err != nil { // #nosec G302 -- a read-only folder under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // #nosec G302 -- restored
	want(t, "read-only folder", b.changePassword(s, credBody("admin", "admin", newPassword)), 503, server.CodeUnavailable)
	if m := sessionState(t, b.get("/api/auth/session", s.headers()...)); m["authenticated"] != true || m["must_change_password"] != true {
		t.Fatalf("after a failed write: %v", m)
	}
}

// TestCredentialsManagedByRoot: root's file decides, 409.
func TestCredentialsManagedByRoot(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	want(t, "root's file", b.changePassword(s, credBody(password, "admin", newPassword)), 409, server.CodeCredentialsManaged)
}

// TestNotConfiguredOnlyRefused (D12): not_configured means only a refused file.
func TestNotConfiguredOnlyRefused(t *testing.T) {
	b := defaultBed(t, nil)
	_, a := b.signInAs(req{}, "wrong password")
	want(t, "default state", a, 401, server.CodeBadCredentials)
	if err := os.WriteFile(b.loginPath, []byte("not a hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, a = b.signInAs(req{}, "admin")
	want(t, "refused root file", a, 409, server.CodeNotConfigured)
}

// TestChangeRotatesCallerSessionHTTP (D6): old cookie 401 session_expired, new cookie and new
// CSRF work, other sessions end.
func TestChangeRotatesCallerSessionHTTP(t *testing.T) {
	b := defaultBed(t, nil)
	other := b.signInDefault()
	s := b.signInDefault()
	a := b.changePassword(s, credBody("admin", "admin", newPassword))
	want(t, "change", a, 200, "")
	var body map[string]any
	_ = json.Unmarshal(a.body, &body)
	if body["admin_username"] != "admin" || body["must_change_password"] != false {
		t.Fatalf("answer %v", body)
	}
	fresh := sessionOf(t, a)
	if fresh.cookie == s.cookie || fresh.csrf == s.csrf {
		t.Fatal("cookie or CSRF not rotated")
	}
	for _, old := range []session{s, other} {
		want(t, "old session", b.post("/api/auth/logout", "", old.headers()...), 401, server.CodeSessionExpired)
	}
	b.clk.Advance(11 * time.Second)
	if m := sessionState(t, b.get("/api/auth/session", fresh.headers()...)); m["authenticated"] != true || m["must_change_password"] != false {
		t.Fatalf("new session %v", m)
	}
}

// TestShellFlow (U-01 contract, HTTP only): login admin/admin, session must_change, the change,
// readSession with the new cookie, a gated route now 200.
func TestShellFlow(t *testing.T) {
	e := &echo{}
	b := defaultBed(t, nil, e.route("test.owner", "GET", "/api/test/owner", server.RoleOwner, server.RateRead))
	s := b.signInDefault()
	if m := sessionState(t, b.get("/api/auth/session", s.headers()...)); m["must_change_password"] != true {
		t.Fatal("not must-change")
	}
	want(t, "gated", b.get("/api/test/owner", s.headers()...), 403, server.CodePasswordChangeRequired)
	a := b.changePassword(s, credBody("admin", "admin", newPassword))
	want(t, "change", a, 200, "")
	fresh := sessionOf(t, a)
	if m := sessionState(t, b.get("/api/auth/session", fresh.headers()...)); m["authenticated"] != true || m["must_change_password"] != false {
		t.Fatalf("readSession: %v", m)
	}
	want(t, "owner route", b.get("/api/test/owner", fresh.headers()...), 200, "")
	_, again := b.signInAs(req{}, "admin")
	want(t, "admin after the change", again, 401, server.CodeBadCredentials)
}

// TestWeakListMatchesConfig: the server's copy of F-04a's weak list.
func TestWeakListMatchesConfig(t *testing.T) {
	if !slices.Equal(server.WeakValues(), value.WeakValues()) {
		t.Fatalf("server %v, config %v", server.WeakValues(), value.WeakValues())
	}
}

// FuzzCredentialsBody: the strict reader on the route's declaration never panics, refuses with
// a 400 code, and what it takes has every member within its bounds.
func FuzzCredentialsBody(f *testing.F) {
	f.Add([]byte(credBody("admin", "admin", newPassword)))
	f.Add([]byte(`{"current_password":"","username":"admin","password":"x"}`))
	f.Add([]byte(`{"current_password":"a","username":"a\u0000","password":"x","password":"y"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		vals, e := server.ParseBody(raw, server.CredentialsFields())
		if e != nil {
			if server.StatusOf(e.Code) != 400 {
				t.Fatalf("refusal %+v", e)
			}
			return
		}
		acceptedCredentials(t, vals)
	})
}

// acceptedCredentials fails when an accepted body is outside the declared bounds.
func acceptedCredentials(t *testing.T, vals server.Values) {
	t.Helper()
	for _, name := range []string{"current_password", "password"} {
		if v := vals.Str(name); len(v) < 1 || len(v) > 128 || !utf8.ValidString(v) {
			t.Fatalf("%s %q", name, v)
		}
	}
	if u := vals.Str("username"); len(u) < 1 || len(u) > 64 || strings.ContainsFunc(u, notUser64) {
		t.Fatalf("username %q", u)
	}
}

// notUser64 is a rune outside the type user64 (F-04e 4.6.4).
func notUser64(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-')
}

// Review M4: a must-change cookie used from a public peer (trusted network) cannot change the
// password with the factory one: the default needs D5(a) at the change as at the login.
func TestCredentialsDefaultFromPublicPeer(t *testing.T) {
	b := defaultBed(t, func(c *server.Config) { c.Trust = trustEverything })
	s := b.signInDefault()
	b.clk.Advance(time.Second)
	a := b.do(req{method: "POST", target: "/api/system/credentials", body: credBody("admin", "admin", newPassword),
		headers: s.headers(), remote: farClient})
	want(t, "change from a public peer", a, 401, server.CodeBadCredentials)
	if b.login.Source() != login.SourceDefault || b.login.Stats().Failed != 1 {
		t.Fatalf("source %s, %d failures", b.login.Source(), b.login.Stats().Failed)
	}
}

// Review M5: a mapped public address is refused by the address rule itself.
func TestDefaultPeerMappedPublic(t *testing.T) {
	for _, iface := range []string{"", "eth0", "tailscale0"} {
		for _, listed := range []bool{false, true} {
			if server.DefaultPeer(netip.MustParseAddr("::ffff:192.0.2.1"), iface, listed) {
				t.Fatalf("::ffff:192.0.2.1 accepted on %q listed %v", iface, listed)
			}
		}
	}
	if !server.DefaultPeer(netip.MustParseAddr("::ffff:127.0.0.1"), "", false) {
		t.Fatal("mapped loopback refused")
	}
}

// TestCredentialsAudited (SETWEB slice 1): an accepted change writes one audit line with the
// event alone; a refused one writes none; no password reaches the line.
func TestCredentialsAudited(t *testing.T) {
	var lines [][]string
	var events []string
	b := defaultBed(t, func(c *server.Config) {
		c.Audit = func(event string, names []string) { events, lines = append(events, event), append(lines, names) }
	})
	s := b.signInDefault()
	want(t, "wrong", b.changePassword(s, credBody("wrong-current", "admin", newPassword)), 401, server.CodeBadCredentials)
	if len(events) != 0 {
		t.Fatalf("a refused change was audited: %v", events)
	}
	want(t, "change", b.changePassword(s, credBody("admin", "admin", newPassword)), 200, "")
	if len(events) != 1 || events[0] != server.EventPasswordChanged || len(lines[0]) != 0 {
		t.Fatalf("audit %v %v", events, lines)
	}
}
