//go:build !router

package server_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

func sessionState(t *testing.T, a answer) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.body, &m); err != nil || a.status != 200 {
		t.Fatalf("session: %d %q %v", a.status, a.body, err)
	}
	return m
}

// REQ-RM-0033, REQ-RE-0117: a session login; the cookie and the answer have F-04e's form.
func TestLoginLogout(t *testing.T) {
	b := newBed(t, nil)
	if m := sessionState(t, b.get("/api/auth/session")); m["authenticated"] != false || m["first_start_open"] != false || len(m) != 2 {
		t.Fatalf("without a session: %v", m)
	}
	b.clk.Advance(time.Second)
	a := b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	want(t, "login", a, 200, "")
	cookie := a.header.Get("Set-Cookie")
	for _, part := range []string{"nmb_sid=", "Path=/", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(cookie, part) {
			t.Fatalf("cookie %q lacks %q", cookie, part)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Fatalf("Secure on plain HTTP: %q", cookie)
	}
	var out map[string]any
	_ = json.Unmarshal(a.body, &out)
	wantExpiry := float64(b.clk.Wall().Add(12 * time.Hour).UnixMilli())
	if out["user"] != "admin" || out["role"] != "owner" || out["idle_timeout_s"] != float64(1800) || out["expires_ts"] != wantExpiry {
		t.Fatalf("login answer: %v (want expires_ts %v)", out, wantExpiry)
	}
	value, _, _ := strings.Cut(strings.TrimPrefix(cookie, "nmb_sid="), ";")
	s := session{cookie: value, csrf: out["csrf"].(string)}
	m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+s.cookie))
	if m["authenticated"] != true || m["csrf"] != s.csrf || m["expires_ts"] != wantExpiry {
		t.Fatalf("with the session: %v", m)
	}
	want(t, "logout", b.post("/api/auth/logout", "", s.headers()...), 200, "")
	if m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+s.cookie)); m["authenticated"] != false {
		t.Fatalf("after logout: %v", m)
	}
	want(t, "logout again", b.post("/api/auth/logout", "", s.headers()...), 401, server.CodeSessionExpired)
}

// REQ-RE-0333: logout tells the browser to drop the cookie.
func TestLogoutClearSiteData(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	a := b.post("/api/auth/logout", "{}", s.headers()...)
	want(t, "logout", a, 200, "")
	if got := a.header.Get("Clear-Site-Data"); got != `"cookies"` {
		t.Fatalf("Clear-Site-Data %q", got)
	}
	if c := a.header.Get("Set-Cookie"); !strings.HasPrefix(c, "nmb_sid=;") || !strings.Contains(c, "Max-Age=0") {
		t.Fatalf("cookie not cleared: %q", c)
	}
	if string(a.body) != "{}" {
		t.Fatalf("body %q", a.body)
	}
}

// F-04e 4.3.2: a wrong user and a wrong password get the same answer; a right password under
// a wrong user name opens nothing.
func TestWrongUserSameAsWrongPassword(t *testing.T) {
	b := newBed(t, nil)
	b.clk.Advance(time.Second)
	wrongUser := b.post("/api/auth/login", `{"username":"root","password":"`+password+`"}`)
	b.clk.Advance(time.Second)
	wrongPass := b.post("/api/auth/login", `{"username":"admin","password":"not the password"}`)
	want(t, "wrong user", wrongUser, 401, server.CodeBadCredentials)
	want(t, "wrong password", wrongPass, 401, server.CodeBadCredentials)
	if string(wrongUser.body) != string(wrongPass.body) || wrongUser.header.Get("Set-Cookie") != "" {
		t.Fatalf("answers differ or a cookie was set:\n%s\n%s", wrongUser.body, wrongPass.body)
	}
	if n := b.login.Stats().Sessions; n != 0 {
		t.Fatalf("%d sessions after two refused logins", n)
	}
	b.clk.Advance(time.Second)
	want(t, "empty user name (brief Q3)", b.post("/api/auth/login", `{"username":"","password":"`+password+`"}`), 200, "")
}

// REQ-RM-1081, REQ-CL-0448: the login is rate limited; a locked source is refused with
// Retry-After even for the right password.
func TestLoginLocked(t *testing.T) {
	b := newBed(t, nil)
	for i := range 3 {
		b.clk.Advance(time.Second)
		a := b.post("/api/auth/login", `{"username":"admin","password":"wrong password `+strconv.Itoa(i)+`"}`)
		want(t, "failure", a, 401, server.CodeBadCredentials)
	}
	b.clk.Advance(time.Second)
	a := b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	want(t, "locked", a, 429, server.CodeLoginLocked)
	e := a.errorOf(t)
	if a.header.Get("Retry-After") != strconv.FormatInt(e.RetryAfterS, 10) || e.RetryAfterS < 1 || a.header.Get("Set-Cookie") != "" {
		t.Fatalf("locked answer: %v %+v", a.header, e)
	}
}

// KF-0056 on the general build (brief S-01h section 0, D2): no login file is the factory
// default admin/admin with the forced change, not "no login"; any other password is wrong.
// The router build keeps S-01r's rule (login TestRouterHasNoDefault, lite's tests).
func TestNoLoginFileIsDefault(t *testing.T) {
	b := newBed(t, nil)
	if err := os.Remove(b.loginPath); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{password, "password", "nmb"} {
		b.clk.Advance(time.Second)
		a := b.post("/api/auth/login", `{"username":"admin","password":"`+pw+`"}`)
		want(t, "another password without a file", a, 401, server.CodeBadCredentials)
	}
	b.clk.Advance(time.Minute)
	a := b.post("/api/auth/login", `{"username":"admin","password":"admin"}`)
	want(t, "admin without a file", a, 200, "")
	if m := sessionState(t, a); m["must_change_password"] != true {
		t.Fatalf("the default session is not must-change: %v", m)
	}
}

// The login file is the one place of the password: a changed file ends every session.
func TestPasswordChangeEndsSessions(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	b.setPassword("another long password")
	b.clk.Advance(11 * time.Second) // the login package looks at the file every 10 s
	if m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+s.cookie)); m["authenticated"] != false {
		t.Fatalf("the session outlived the password: %v", m)
	}
	want(t, "old session", b.post("/api/auth/logout", "", s.headers()...), 401, server.CodeSessionExpired)
}

// F-04e 4.3.2: at most 8 sessions; a ninth ends the oldest. Idle 30 min.
func TestSessionCap8(t *testing.T) {
	b := newBed(t, nil)
	var all []session
	for range 9 {
		all = append(all, b.signIn())
	}
	if m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+all[0].cookie)); m["authenticated"] != false {
		t.Fatal("the oldest of nine sessions is still live")
	}
	for i, s := range all[1:] {
		if m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+s.cookie)); m["authenticated"] != true {
			t.Fatalf("session %d of the newest eight is gone", i+1)
		}
	}
	b.clk.Advance(31 * time.Minute)
	if m := sessionState(t, b.get("/api/auth/session", "Cookie: nmb_sid="+all[8].cookie)); m["authenticated"] != false {
		t.Fatal("a session idle for 31 minutes is still live")
	}
}

// A cookie that has not exactly the form is never looked up, and two cookies of the name are
// no session.
func TestCookieForm(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	bad := []string{
		"nmb_sid=" + s.cookie[:42],
		"nmb_sid=" + s.cookie + "A",
		"nmb_sid=" + strings.Repeat("!", 43),
		"nmb_sid=" + s.cookie + "; nmb_sid=" + s.cookie,
		"nmb_s=" + s.cookie,
	}
	for _, c := range bad {
		if m := sessionState(t, b.get("/api/auth/session", "Cookie: "+c)); m["authenticated"] != false {
			t.Fatalf("cookie %q counted as a session", c)
		}
	}
}

// KF-0077, KF-0282 (Python wrong, server.py 1414-1422: a POST without Origin and Referer
// passed): without any browser mark the token is still needed.
func TestCSRFNoHeadersStillNeedsToken(t *testing.T) {
	e := &echo{}
	b := newBed(t, nil, e.route("test.act", "POST", "/api/test/act", server.RoleOwner, server.RateAction))
	s := b.signIn()
	want(t, "no token", b.post("/api/test/act", "{}", "Cookie: nmb_sid="+s.cookie), 403, server.CodeCSRF)
	want(t, "logout without token", b.post("/api/auth/logout", "", "Cookie: nmb_sid="+s.cookie), 403, server.CodeCSRF)
	if e.runs.Load() != 0 {
		t.Fatal("the handler ran without a token")
	}
	want(t, "with token", b.post("/api/test/act", "{}", s.headers()...), 200, "")
	if e.runs.Load() != 1 {
		t.Fatalf("runs %d", e.runs.Load())
	}
}

// REQ-RM-0033: the token has one shape (43 base64url characters); anything else is refused
// before a comparison, and another session's token is not this session's.
func TestCSRFTokenConstantShape(t *testing.T) {
	e := &echo{}
	b := newBed(t, nil, e.route("test.act", "POST", "/api/test/act", server.RoleOwner, server.RateAction))
	s, other := b.signIn(), b.signIn()
	flipped := "A" + s.csrf[1:]
	if s.csrf[0] == 'A' {
		flipped = "B" + s.csrf[1:]
	}
	for _, token := range []string{"", s.csrf[:42], s.csrf + "A", s.csrf[:42] + "=", s.csrf[:42] + "+", flipped, other.csrf, s.cookie} {
		b.clk.Advance(time.Second)
		a := b.post("/api/test/act", "{}", "Cookie: nmb_sid="+s.cookie, "X-NMB-CSRF: "+token)
		want(t, "token "+strconv.Quote(token), a, 403, server.CodeCSRF)
	}
	a := b.do(req{method: "POST", target: "/api/test/act", body: "{}",
		headers: []string{"Cookie: nmb_sid=" + s.cookie, "X-NMB-CSRF: " + s.csrf, "X-NMB-CSRF: " + s.csrf}})
	want(t, "the token twice", a, 403, server.CodeCSRF)
	if e.runs.Load() != 0 {
		t.Fatal("the handler ran")
	}
	if s.csrf == other.csrf || s.csrf == s.cookie {
		t.Fatal("tokens are not per session")
	}
}

// F-04e 4.4 point 2: cross-site marks refuse a POST, the login included.
func TestCSRFCrossOrigin(t *testing.T) {
	e := &echo{}
	b := newBed(t, nil, e.route("test.act", "POST", "/api/test/act", server.RoleOwner, server.RateAction))
	s := b.signIn()
	cross := [][]string{
		{"Sec-Fetch-Site: cross-site"},
		{"Sec-Fetch-Site: same-site"},
		{"Origin: http://evil.example"},
		{"Origin: https://localhost"},
		{"Origin: null"},
		{"Origin: http://localhost:81"},
		{"Origin: http://localhost/x"},
		{"Origin: http://localhost/"},
		{"Origin: http://localhost?a"},
		{"Origin: http://u@localhost"},
		{"Origin: http://u:p@localhost"},
	}
	for _, marks := range cross {
		b.clk.Advance(time.Second)
		a := b.post("/api/test/act", "{}", append(s.headers(), marks...)...)
		want(t, "owner POST "+marks[0], a, 403, server.CodeCrossOrigin)
		a = b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`, marks...)
		want(t, "login "+marks[0], a, 403, server.CodeCrossOrigin)
	}
	if e.runs.Load() != 0 || b.login.Stats().OK != 1 {
		t.Fatalf("something ran: %d runs, %d logins", e.runs.Load(), b.login.Stats().OK)
	}
	for _, marks := range [][]string{{"Sec-Fetch-Site: same-origin", "Origin: http://localhost"}, {"Sec-Fetch-Site: none"}} {
		b.clk.Advance(time.Second)
		want(t, "same origin", b.post("/api/test/act", "{}", append(s.headers(), marks...)...), 200, "")
	}
}

// F-04e 4.4 point 3: a body that is not empty must be application/json.
func TestCSRFContentType(t *testing.T) {
	e := &echo{}
	b := newBed(t, nil, e.route("test.act", "POST", "/api/test/act", server.RoleOwner, server.RateAction))
	s := b.signIn()
	for _, ctype := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", ""} {
		b.clk.Advance(time.Second)
		a := b.post("/api/test/act", "{}", append(s.headers(), "Content-Type: "+ctype)...)
		want(t, "type "+ctype, a, 415, server.CodeUnsupportedMedia)
		a = b.post("/api/auth/login", `{"username":"admin","password":"`+password+`"}`, "Content-Type: "+ctype)
		want(t, "login type "+ctype, a, 415, server.CodeUnsupportedMedia)
	}
	if e.runs.Load() != 0 {
		t.Fatal("the handler ran")
	}
	b.clk.Advance(time.Second)
	a := b.post("/api/test/act", "{}", append(s.headers(), "Content-Type: application/json; charset=utf-8")...)
	want(t, "json with charset", a, 200, "")
	want(t, "empty body, no type", b.post("/api/test/act", "", s.headers()...), 200, "")
}
