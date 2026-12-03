package lite

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The server's side of the login (package S-01r): every route but the open ones asks Auth,
// the POSTs need their own Origin, the cookie is set and cleared with the right attributes,
// and a stream ends with its session. The login itself (hash, table, limits) is tested in
// internal/web/login, also end to end through this server.

const (
	goodToken  = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff" // #nosec G101 -- a test session token
	otherToken = "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100" // #nosec G101 -- a test session token
	ownHost    = "127.0.0.1:8080"
	ownOrigin  = "http://" + ownHost
)

// openAuth takes every request: the RT-WEB-1 tests of serving run on it; the login's own tests
// (below) run on fakeAuth, and internal/web/login's end-to-end test on the real login.
type openAuth struct{}

func (openAuth) Check(string) bool                    { return true }
func (openAuth) Login(netip.Addr, []byte) LoginAnswer { return LoginAnswer{Result: LoginFailed} }
func (openAuth) Logout(string)                        {}
func (openAuth) Confirm(netip.Addr, string, []byte) LoginAnswer {
	return LoginAnswer{Result: LoginFailed}
}

// fakeAuth holds a set of live tokens and one answer for Login, and records what it got.
type fakeAuth struct {
	mu       sync.Mutex
	live     map[string]bool
	answer   LoginAnswer
	tried    []string
	peers    []netip.Addr
	checked  []string
	loggedOf []string
	// confirmAnswer is what Confirm answers (the zero value: LoginOK); confirms what it got
	confirmAnswer LoginAnswer
	confirms      []confirmCall
}

func (f *fakeAuth) Confirm(peer netip.Addr, token string, pw []byte) LoginAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, confirmCall{peer, token, string(pw)})
	if f.confirmAnswer.Result == "" {
		return LoginAnswer{Result: LoginOK}
	}
	return f.confirmAnswer
}

func (f *fakeAuth) confirmed() []confirmCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]confirmCall(nil), f.confirms...)
}

func newFakeAuth() *fakeAuth {
	return &fakeAuth{live: map[string]bool{goodToken: true}, answer: LoginAnswer{Result: LoginOK, Token: otherToken, MaxAge: 12 * time.Hour}}
}

func (f *fakeAuth) Check(token string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked = append(f.checked, token)
	return token != "" && f.live[token]
}

func (f *fakeAuth) Login(peer netip.Addr, pw []byte) LoginAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tried = append(f.tried, string(pw))
	f.peers = append(f.peers, peer)
	return f.answer
}

func (f *fakeAuth) Logout(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loggedOf = append(f.loggedOf, token)
	delete(f.live, token)
}

func (f *fakeAuth) set(token string, live bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live[token] = live
}

// checks counts the checks of token so far.
func (f *fakeAuth) checks(token string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.checked {
		if c == token {
			n++
		}
	}
	return n
}

// beatUntil steps the clock one heartbeat once the stream's ticker is the one timer pending.
// The ticker is made before the stream's first write timer, so a count of one means the
// catch-up's write timer is stopped and nothing else is armed; a heartbeat step with that write
// timer still pending would fire it and close the stream without a check (gate INT-2e, -race
// under load), a step before the ticker existed waited for nothing (INT-2d run E).
func beatUntil(t *testing.T, b *bed, fa *fakeAuth, checks int) {
	t.Helper()
	waitFor(t, "the ticker alone", func() bool { return b.clk.Pending() == 1 })
	b.clk.Advance(defaultHeartbeat)
	waitFor(t, "the session check", func() bool { return fa.checks(goodToken) != checks })
}

func (f *fakeAuth) tries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tried...)
}

func authBed(t *testing.T) (*bed, *fakeAuth) {
	t.Helper()
	fa := newFakeAuth()
	return newBed(t, func(c *Config) { c.Auth = fa }), fa
}

// do sends one raw request (head lines without the end) on its own connection.
func (b *bed) do(lines string, body string) response {
	b.t.Helper()
	c := b.dial(private4(20).String() + ":40010")
	defer func() { _ = c.Close() }()
	raw := lines + "\r\nConnection: close\r\n"
	if body != "" {
		raw += "Content-Length: " + strconv.Itoa(len(body)) + "\r\n"
	}
	return send(b.t, c, bufio.NewReader(c), raw+"\r\n"+body, strings.HasPrefix(lines, "HEAD "))
}

func loginReq(origin string) string {
	h := "POST /api/login HTTP/1.1\r\nHost: " + ownHost + "\r\nContent-Type: application/x-www-form-urlencoded;charset=UTF-8"
	if origin != "" {
		h += "\r\nOrigin: " + origin
	}
	return h
}

func cookie(token string) string { return "Cookie: " + CookieName + "=" + token }

// TestEveryRouteNeedsSession (R5): every entry of the route table that is not open answers 401
// without a session (JSON below /api/, the shell otherwise), with one; the open ones never 401.
func TestEveryRouteNeedsSession(t *testing.T) {
	b, _ := authBed(t)
	for _, e := range routes() {
		lines, body, path := routeRequest(e)
		r := b.do(lines, body)
		if e.open {
			if r.status == 401 && e.path != "/api/login" {
				t.Errorf("%s: open route answered 401", path)
			}
			continue
		}
		checkUnauthorized(t, path, r)
		if e.method == methodGet {
			if r := b.do(lines+"\r\n"+cookie(goodToken), ""); r.status == 401 {
				t.Errorf("%s with a session: 401", path)
			}
		}
	}
}

// TestOpenRoutesFixed (R5): the open set is this fixed list, not read from the table; every
// other address, page or /api/, answers 401 without a session.
func TestOpenRoutesFixed(t *testing.T) {
	want := map[string]bool{"GET /login": true, "GET /assets/...": true, "POST /api/login": true}
	got := map[string]bool{}
	for _, e := range routes() {
		if e.open {
			k := e.method + " " + e.path
			if e.prefix {
				k += "..."
			}
			got[k] = true
		}
	}
	if len(got) != len(want) {
		t.Errorf("open routes %v, want %v", got, want)
	}
	for k := range got {
		if !want[k] {
			t.Errorf("open route %s is not in the fixed list", k)
		}
	}
	b, _ := authBed(t)
	for _, p := range []string{"/", "/speed", "/outages", "/history", "/settings", "/anything",
		"/api/status", "/api/outages", "/api/session", "/api/speed/results", "/api/stream?topics=line", "/api/nothing"} {
		checkUnauthorized(t, p, b.do("GET "+p+" HTTP/1.1\r\nHost: "+ownHost+"\r\nAccept-Encoding: gzip", ""))
	}
	r := b.do("POST /api/logout HTTP/1.1\r\nHost: "+ownHost+"\r\nOrigin: "+ownOrigin, "")
	checkUnauthorized(t, "/api/logout", r)
	if r := b.do("POST /api/logout HTTP/1.1\r\nHost: "+ownHost, ""); r.status != 403 {
		t.Errorf("logout without session and Origin: %d", r.status)
	}
}

// routeRequest is a request for a route of the table: its head lines, body and address.
func routeRequest(e routeEntry) (lines, body, path string) {
	path = e.path
	switch {
	case path == "/api/stream":
		path += "?topics=line"
	case e.prefix && path == "/":
		path = "/speed"
	case e.prefix:
		path += "nothing"
	}
	if e.method == methodPost {
		return "POST " + path + " HTTP/1.1\r\nHost: " + ownHost + "\r\nOrigin: " + ownOrigin + "\r\nContent-Type: " + typeForm, bodyFor(e), path
	}
	return "GET " + path + " HTTP/1.1\r\nHost: " + ownHost + "\r\nAccept-Encoding: gzip", "", path
}

// checkUnauthorized: 401, never cached; the error body below /api/, the shell otherwise.
func checkUnauthorized(t *testing.T, path string, r response) {
	t.Helper()
	if r.status != 401 || r.header["cache-control"] != cacheNever {
		t.Errorf("%s without a session: %d %v", path, r.status, r.header)
	}
	if strings.HasPrefix(path, apiPrefix) {
		var e apiError
		if json.Unmarshal(r.body, &e) != nil || e.Code != "login_required" || e.Key != "error.login_required" {
			t.Errorf("%s: body %s", path, r.body)
		}
	} else if r.header["content-type"] != "text/html; charset=utf-8" {
		t.Errorf("%s: 401 without the shell: %v", path, r.header)
	}
}

// TestStreamNeedsSession (R5, attack "SSE without session"): no watch is taken without one.
func TestStreamNeedsSession(t *testing.T) {
	b, _ := authBed(t)
	for _, extra := range []string{"", "\r\n" + cookie("not-a-token"), "\r\n" + cookie(otherToken)} {
		r := b.do("GET /api/stream?topics=line HTTP/1.1\r\nHost: "+ownHost+extra, "")
		if r.status != 401 {
			t.Fatalf("stream %q: %d", extra, r.status)
		}
	}
	if b.watches.Load() != 0 {
		t.Fatal("a stream without a session subscribed to the records")
	}
}

// TestExpiredSessionEndsStream (R5, attack "expired sessions"): when the session ends, the
// next record or heartbeat ends the stream and sends nothing.
func TestExpiredSessionEndsStream(t *testing.T) {
	for _, viaBeat := range []bool{false, true} {
		b, fa := authBed(t)
		c := b.dial("127.0.0.1:40004")
		_, _ = io.WriteString(c, "GET /api/stream?topics=line HTTP/1.1\r\nHost: 127.0.0.1\r\n"+cookie(goodToken)+"\r\n\r\n")
		br := bufio.NewReader(c)
		if r := readResponse(t, br, true); r.status != 200 {
			t.Fatalf("stream: %d", r.status)
		}
		ev := events{t, br}
		ev.catchUp(TopicLine)
		fa.set(goodToken, false)
		checks := fa.checks(goodToken)
		read := make(chan []byte, 1)
		go func() { rest, _ := io.ReadAll(br); read <- rest }()
		if viaBeat {
			beatUntil(t, b, fa, checks)
		} else {
			b.publish(with(t, b.record, func(d, _ map[string]any) { d["probe_state"] = "down" }))
		}
		rest := <-read
		if len(bytes.TrimSpace(rest)) != 0 {
			t.Fatalf("after the session ended the stream sent %q", rest)
		}
		if fa.checks(goodToken) == checks {
			t.Fatal("the stream ended without checking the session")
		}
	}
}

// TestLoginRefusesForeignOrigin (R6, attack "POST from a foreign Origin"): none, null, another
// site, another scheme or port: 403 and the password is never tried.
func TestLoginRefusesForeignOrigin(t *testing.T) {
	b, fa := authBed(t)
	for _, origin := range []string{"", "null", "http://evil.example", "https://" + ownHost, "http://127.0.0.1:8081", "http://" + ownHost + "/"} {
		if r := b.do(loginReq(origin), "password=correct+horse+1"); r.status != 403 {
			t.Errorf("Origin %q: %d", origin, r.status)
		}
	}
	if len(fa.tries()) != 0 {
		t.Fatal("a foreign POST reached the login")
	}
	if r := b.do(loginReq(ownOrigin)+"\r\nOrigin: "+ownOrigin, "password=correct+horse+1"); r.status != 400 {
		t.Errorf("two Origin headers: %d", r.status)
	}
}

// TestLogoutRefusesForeignOrigin (R6): a foreign logout ends nothing.
func TestLogoutRefusesForeignOrigin(t *testing.T) {
	b, fa := authBed(t)
	r := b.do("POST /api/logout HTTP/1.1\r\nHost: "+ownHost+"\r\nOrigin: http://evil.example\r\n"+cookie(goodToken), "")
	if r.status != 403 || len(fa.loggedOf) != 0 {
		t.Fatalf("foreign logout: %d, logged out %v", r.status, fa.loggedOf)
	}
}

// TestNoOtherPost (R6): POST is refused on every other address, GET on the POST addresses.
func TestNoOtherPost(t *testing.T) {
	b, _ := authBed(t)
	for _, p := range []string{"/", "/speed", "/api/status", "/api/stream", "/api/session", "/assets/x", "/login", "/api/settings", "/api/speed/results"} {
		r := b.do("POST "+p+" HTTP/1.1\r\nHost: "+ownHost+"\r\nOrigin: "+ownOrigin+"\r\n"+cookie(goodToken), "")
		if r.status != 405 || r.header["allow"] != "GET, HEAD" {
			t.Errorf("POST %s: %d %v", p, r.status, r.header)
		}
	}
	for _, p := range []string{"/api/login", "/api/logout", "/api/settings/save", "/api/settings/reset", "/api/speed/run", "/api/speed/stop"} {
		r := b.do("GET "+p+" HTTP/1.1\r\nHost: "+ownHost+"\r\n"+cookie(goodToken), "")
		if r.status != 405 || r.header["allow"] != "POST" {
			t.Errorf("GET %s: %d %v", p, r.status, r.header)
		}
	}
	for _, m := range []string{"PUT", "DELETE", "PATCH", "OPTIONS"} {
		if r := b.do(m+" /api/login HTTP/1.1\r\nHost: "+ownHost, ""); r.status != 405 {
			t.Errorf("%s: %d", m, r.status)
		}
	}
}

// TestCookieAttributes (R3): a login sets HttpOnly, SameSite=Strict, Path=/ and the Max-Age;
// logout clears it; no Secure flag (plain HTTP, brief D5).
func TestCookieAttributes(t *testing.T) {
	b, fa := authBed(t)
	r := b.do(loginReq(ownOrigin), "password=correct%20horse+battery%21")
	want := CookieName + "=" + otherToken + "; Path=/; HttpOnly; SameSite=Strict; Max-Age=43200"
	if r.status != 204 || r.header["set-cookie"] != want || r.header["cache-control"] != cacheNever {
		t.Fatalf("login: %d %v", r.status, r.header)
	}
	if got := fa.tries(); len(got) != 1 || got[0] != "correct horse battery!" || fa.peers[0] != private4(20) {
		t.Fatalf("login got %q from %v", got, fa.peers)
	}
	r = b.do("POST /api/logout HTTP/1.1\r\nHost: "+ownHost+"\r\nOrigin: "+ownOrigin+"\r\n"+cookie(goodToken), "")
	if r.status != 204 || r.header["set-cookie"] != CookieName+"=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0" || len(fa.loggedOf) != 1 || fa.loggedOf[0] != goodToken {
		t.Fatalf("logout: %d %v %v", r.status, r.header, fa.loggedOf)
	}
	if r := b.do("GET /api/status HTTP/1.1\r\nHost: "+ownHost+"\r\n"+cookie(goodToken), ""); r.status != 401 {
		t.Fatalf("after logout: %d", r.status)
	}
}

// TestCookieForgery (attack "cookie forgery"): a value of the wrong form, upper-case hex, a
// second session cookie or one in a second header never reaches Check as a token.
func TestCookieForgery(t *testing.T) {
	b, fa := authBed(t)
	for _, h := range []string{
		cookie(strings.ToUpper(goodToken)),
		cookie(goodToken[:63]),
		cookie(goodToken + "0"),
		cookie(goodToken) + "; " + CookieName + "=" + otherToken,
		cookie(goodToken) + "\r\n" + cookie(goodToken),
		"Cookie: x" + CookieName + "=" + goodToken,
	} {
		if r := b.do("GET /api/status HTTP/1.1\r\nHost: "+ownHost+"\r\n"+h, ""); r.status != 401 {
			t.Errorf("%q: %d", h, r.status)
		}
	}
	for _, tok := range fa.checked {
		if tok != "" {
			t.Fatalf("Check got %q", tok)
		}
	}
	if r := b.do("GET /api/status HTTP/1.1\r\nHost: "+ownHost+"\r\nCookie: theme=dark; "+CookieName+"="+goodToken, ""); r.status != 200 {
		t.Fatalf("a good cookie beside another: %d", r.status)
	}
}

// TestLoginAnswers: every outcome of Login has its status, code and Retry-After; nothing of the
// password comes back.
func TestLoginAnswers(t *testing.T) {
	b, fa := authBed(t)
	for _, c := range []struct {
		ans    LoginAnswer
		status int
		code   string
		retry  string
	}{
		{LoginAnswer{Result: LoginFailed}, 401, "login_failed", ""},
		{LoginAnswer{Result: LoginLocked, Retry: 2500 * time.Millisecond}, 429, "login_locked", "3"},
		{LoginAnswer{Result: LoginBusy, Retry: time.Second}, 429, "login_busy", "1"},
		{LoginAnswer{Result: LoginNoLogin}, 503, "no_login", "2"},
		{LoginAnswer{Result: LoginUnavailable}, 503, "unavailable", "2"},
	} {
		fa.answer = c.ans
		r := b.do(loginReq(ownOrigin), "password=secret-password-1")
		var e apiError
		_ = json.Unmarshal(r.body, &e)
		if r.status != c.status || e.Code != c.code || r.header["retry-after"] != c.retry || r.header["set-cookie"] != "" || bytes.Contains(r.body, []byte("secret")) {
			t.Errorf("%s: %d %s %v", c.ans.Result, r.status, r.body, r.header)
		}
	}
}

// TestLoginBodyRules (R6, 4.4): the form type only, the one field, at most 256 bytes.
func TestLoginBodyRules(t *testing.T) {
	b, fa := authBed(t)
	for _, c := range []struct {
		lines, body string
		status      int
	}{
		{strings.Replace(loginReq(ownOrigin), typeForm+";charset=UTF-8", "application/json", 1), `{"password":"x"}`, 400},
		{loginReq(ownOrigin), "password=a&x=b", 400},
		{loginReq(ownOrigin), "user=a", 400},
		{loginReq(ownOrigin), "password=%zz", 400},
		{loginReq(ownOrigin), "password=" + strings.Repeat("a", maxBody), 431},
		{loginReq(ownOrigin) + "\r\nTransfer-Encoding: chunked", "password=a", 400},
	} {
		if r := b.do(c.lines, c.body); r.status != c.status {
			t.Errorf("%q: %d, want %d", c.body, r.status, c.status)
		}
	}
	if n := len(fa.tries()); n != 0 {
		t.Fatalf("%d bad bodies reached the login", n)
	}
}

func TestParseLoginForm(t *testing.T) {
	for in, want := range map[string]string{"password=a+b%2Bc%25": "a b+c%", "password=%C3%A9t%C3%A9": "été"} {
		if got, ok := parseLoginForm([]byte(in)); !ok || string(got) != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "password=", "password", "Password=a", "password=a=b", "password=%4", "password=%g0", "x=1&password=a"} {
		if _, ok := parseLoginForm([]byte(in)); ok {
			t.Errorf("%q taken", in)
		}
	}
}

// FuzzLoginForm: the parser never panics, never returns more bytes than it got, and what it
// takes encodes back to a form it takes again with the same value.
func FuzzLoginForm(f *testing.F) {
	for _, s := range []string{"password=abc", "password=a+b%20c", "password=%", "password=&", "password=%zz"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		got, ok := parseLoginForm(body)
		if !ok {
			return
		}
		if len(got) == 0 || len(got) > len(body) {
			t.Fatalf("%q gave %q", body, got)
		}
		var enc strings.Builder
		for _, c := range got {
			enc.WriteString("%")
			enc.WriteString(strings.ToUpper(string("0123456789abcdef"[c>>4]) + string("0123456789abcdef"[c&15])))
		}
		again, ok := parseLoginForm([]byte("password=" + enc.String()))
		if !ok || !bytes.Equal(again, got) {
			t.Fatalf("round trip of %q: %q", got, again)
		}
	})
}

// TestNewNeedsAuth: no server without a login (fail closed).
func TestNewNeedsAuth(t *testing.T) {
	b, _ := authBed(t)
	cfg := b.srv.cfg
	cfg.Auth = nil
	if _, err := New(cfg); err == nil {
		t.Fatal("a server without Auth was made")
	}
}
