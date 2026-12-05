//go:build !router

package server

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"

	"nmb/internal/web/lite"
	"nmb/internal/web/login"
)

// Login, session and logout (F-04e 4.3.2; brief D2, Q2, Q3). The sessions, the password hash
// and the login's lockout are internal/web/login's; this file is their HTTP form for the
// general build: the cookie nmb_sid with 43 base64url characters (the login package's token is
// the same 32 bytes as hex), one owner whose user name is fixed.
//
// A wrong user name and a wrong password get the same answer after the same work: the hash is
// computed in both cases, and a session that a right password opened under a wrong user name
// is ended before anything is answered.

const (
	// CookieName is the session cookie of the general build.
	CookieName = "nmb_sid"
	// OwnerName is the one user (brief Q3); the login also takes an empty user name.
	OwnerName  = "admin"
	cookieLen  = 43 // base64url of 32 bytes without padding
	csrfHeader = "X-NMB-CSRF"
	maxUser    = 64
	maxPass    = 128
)

// ownRoutes are the routes of this package (F-04e 4.17, group "Transport, login, pages", the
// part this step builds).
func (s *Server) ownRoutes() []Route {
	return []Route{
		{ID: "page.shell", Method: http.MethodGet, Pattern: "/", Role: RoleAnyone, Rate: RateRead, Lang: true,
			raw: servePage, pages: true, AllowMustChange: true},
		{ID: "asset", Method: http.MethodGet, Pattern: "/assets/{file}", Role: RoleAnyone, Rate: RateRead, raw: serveAsset,
			AllowMustChange: true},
		{ID: "auth.login", Method: http.MethodPost, Pattern: "/api/auth/login", Role: RoleAnyone, Rate: RateLogin,
			Body: []Field{
				{Name: "username", Kind: KindStr, Required: true, Min: 0, Max: maxUser, Check: userName},
				{Name: "password", Kind: KindStr, Required: true, Min: 1, Max: maxPass},
			}, raw: serveLogin, AllowMustChange: true},
		{ID: "auth.session", Method: http.MethodGet, Pattern: "/api/auth/session", Role: RoleAnyone, Rate: RateRead,
			raw: serveSession, AllowMustChange: true},
		{ID: "auth.logout", Method: http.MethodPost, Pattern: "/api/auth/logout", Role: RoleOwner, Rate: RateAction,
			raw: serveLogout, AllowMustChange: true},
		{ID: "health", Method: http.MethodGet, Pattern: "/api/health", Role: RoleAnyone, Rate: RateRead, raw: serveHealth,
			AllowMustChange: true},
		credentialsRoute("sys.credentials", "/api/system/credentials"),
		credentialsRoute("sys.credentials.alias", "/api/credentials"),
	}
}

// userName is the type user64 (F-04e 4.6.4), or empty (brief Q3).
func userName(s string) bool {
	for _, c := range []byte(s) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !letter && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// session reads the session cookie. Exactly one cookie of the name with exactly the right form
// is looked up; anything else is no session.
func (s *Server) session(x *exchange) {
	cookies := x.r.CookiesNamed(CookieName)
	if len(cookies) != 1 || len(cookies[0].Value) != cookieLen {
		return
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cookies[0].Value)
	if err != nil || len(raw) != login.TokenLen {
		return
	}
	x.cookie = cookies[0].Value
	x.token = hex.EncodeToString(raw)
	clear(raw)
	x.session = s.cfg.Auth.Check(x.token)
}

// sessionAnswer is the body of a login and of auth.session with a session.
type sessionAnswer struct {
	Authenticated *bool  `json:"authenticated,omitempty"`
	User          string `json:"user"`
	Role          string `json:"role"`
	CSRF          string `json:"csrf"`
	IdleTimeoutS  int64  `json:"idle_timeout_s"`
	// MustChangePassword: the session may only change the password (brief S-01h D4).
	MustChangePassword bool `json:"must_change_password"`
	// ExpiresTS is absent when the login cannot say how long the session lives.
	ExpiresTS *int64 `json:"expires_ts,omitempty"`
}

func (s *Server) sessionAnswer(token string, authenticated *bool) (sessionAnswer, bool) {
	raw, err := hex.DecodeString(token)
	if err != nil || len(raw) != login.TokenLen {
		return sessionAnswer{}, false
	}
	a := sessionAnswer{Authenticated: authenticated, User: OwnerName, Role: "owner", CSRF: csrfToken(raw),
		IdleTimeoutS: int64(login.IdleExpiry.Seconds()), MustChangePassword: s.cfg.Auth.MustChange(token)}
	clear(raw)
	if left, ok := s.cfg.Auth.Left(token); ok {
		ts := s.cfg.Clock.Wall().Add(left).UnixMilli()
		a.ExpiresTS = &ts
	}
	return a, true
}

// serveLogin is POST /api/auth/login.
func serveLogin(s *Server, x *exchange) {
	user := x.body.Str("username")
	userOK := user == "" || subtle.ConstantTimeCompare([]byte(user), []byte(OwnerName)) == 1
	ans := s.cfg.Auth.LoginFrom(x.peer, []byte(x.body.Str("password")), s.defaultAllowed(x))
	if ans.Result == lite.LoginOK && !userOK {
		s.cfg.Auth.Logout(ans.Token)
		ans = lite.LoginAnswer{Result: lite.LoginFailed}
	}
	switch ans.Result {
	case lite.LoginOK:
	case lite.LoginFailed:
		x.fail(errCode(CodeBadCredentials, "wrong user name or password"))
		return
	case lite.LoginLocked:
		x.fail(&Error{Code: CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: ceilSeconds(ans.Retry)})
		return
	case lite.LoginBusy:
		x.fail(&Error{Code: CodeRateLimited, Detail: "another login is being checked", RetryAfterS: ceilSeconds(ans.Retry)})
		return
	case lite.LoginNoLogin:
		x.fail(errCode(CodeNotConfigured, "no login is set on this box"))
		return
	default:
		x.fail(errCode(CodeUnavailable, "no session could be made"))
		return
	}
	body, ok := s.sessionAnswer(ans.Token, nil)
	if !ok {
		s.cfg.Auth.Logout(ans.Token)
		x.fail(errCode(CodeUnavailable, "no session could be made"))
		return
	}
	setSessionCookie(x, ans.Token)
	writeJSON(x, http.StatusOK, body)
}

// setSessionCookie sends the cookie of a new session (a login or a password change).
func setSessionCookie(x *exchange, token string) {
	raw, _ := hex.DecodeString(token)
	// #nosec G124 -- Secure is set exactly when the answer goes over TLS; the UI speaks plain HTTP by default (REQ-RE-0308)
	http.SetCookie(x.w, &http.Cookie{Name: CookieName, Value: base64.RawURLEncoding.EncodeToString(raw), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: x.r.TLS != nil})
	clear(raw)
}

// serveSession is GET /api/auth/session.
func serveSession(s *Server, x *exchange) {
	yes := true
	if body, ok := s.sessionAnswer(x.token, &yes); ok && x.session {
		writeJSON(x, http.StatusOK, body)
		return
	}
	writeJSON(x, http.StatusOK, struct {
		Authenticated  bool `json:"authenticated"`
		FirstStartOpen bool `json:"first_start_open"`
	}{false, s.cfg.FirstStartOpen != nil && s.cfg.FirstStartOpen()})
}

// serveLogout is POST /api/auth/logout: the session ends and the browser is told to drop the
// cookie (REQ-RE-0333).
func serveLogout(s *Server, x *exchange) {
	s.cfg.Auth.Logout(x.token)
	x.w.Header().Set("Clear-Site-Data", `"cookies"`)
	// #nosec G124 -- an empty cookie that ends the session's; Secure as the session cookie had it
	http.SetCookie(x.w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: x.r.TLS != nil})
	writeJSON(x, http.StatusOK, struct{}{})
}
