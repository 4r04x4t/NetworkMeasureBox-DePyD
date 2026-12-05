//go:build !router

package server

import (
	"crypto/subtle"
	"net/http"

	"nmb/internal/web/login"
)

// sys.credentials (package S-01h, brief 2.2, D6, D7, D9; F-04e 969, T-AUTH-2): the owner
// changes the web password from the page. POST /api/system/credentials and its alias
// /api/credentials, role O, rate class l, CSRF as every POST; the one route besides the
// session's own that a must-change session may call.
//
// Order: root's file decides → 409 credentials_managed; a user name other than admin → 400
// not_allowed; a new password that is the default, weak, out of 10..128 bytes, with a control
// byte, or the current one → 400; the current password through the login's limiter (wrong →
// 401 bad_credentials, counted; locked → 429 login_locked); the new hash to the daemon's own
// file; every session ends and the caller gets a new one (new cookie, new CSRF).

// weakValues is F-04a's weak list (internal/config/value.WeakValues, spec/config/weak-values.json);
// TestWeakListMatchesConfig keeps the copy equal, so this package does not link the config
// schema.
var weakValues = []string{"NetworkMeasureBox123"}

func credentialsRoute(id, pattern string) Route {
	return Route{ID: id, Method: http.MethodPost, Pattern: pattern, Role: RoleOwner, Rate: RateLogin,
		Body: []Field{
			{Name: "current_password", Kind: KindStr, Required: true, Min: 1, Max: maxPass},
			{Name: "username", Kind: KindStr, Required: true, Min: 1, Max: maxUser, Check: userName},
			{Name: "password", Kind: KindStr, Required: true, Min: 1, Max: maxPass},
		}, raw: serveCredentials, AllowMustChange: true}
}

// EventPasswordChanged is the audit event of an accepted password change (package SETWEB).
const EventPasswordChanged = "web_password_changed"

// credentialsAnswer is the body of a change: the new session and the fixed user name.
type credentialsAnswer struct {
	AdminUsername string `json:"admin_username"`
	sessionAnswer
}

// serveCredentials is POST /api/system/credentials.
func serveCredentials(s *Server, x *exchange) {
	if s.cfg.Auth.Source() == login.SourceRoot {
		x.fail(errCode(CodeCredentialsManaged, "the password is set by root on the box"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(x.body.Str("username")), []byte(OwnerName)) != 1 {
		x.fail(fieldError("username", CodeNotAllowed))
		return
	}
	current, next := []byte(x.body.Str("current_password")), []byte(x.body.Str("password"))
	if code := login.CheckNew(current, next, weakValues); code != "" {
		clear(current)
		clear(next)
		x.fail(fieldError("password", code))
		return
	}
	ans := s.cfg.Auth.Change(x.peer, x.token, current, next, s.defaultAllowed(x))
	if e := changeError(ans); e != nil {
		x.fail(e)
		return
	}
	if s.cfg.Audit != nil {
		s.cfg.Audit(EventPasswordChanged, nil) // the event alone: no password, user or token
	}
	body, ok := s.sessionAnswer(ans.Token, nil)
	if !ok {
		x.fail(errCode(CodeUnavailable, "no session could be made"))
		return
	}
	setSessionCookie(x, ans.Token)
	writeJSON(x, http.StatusOK, credentialsAnswer{AdminUsername: OwnerName, sessionAnswer: body})
}

// fieldError is a 400 of one member.
func fieldError(field, code string) *Error {
	return issuesError([]Issue{{Field: field, Code: code}})
}

// changeError is the answer to a refused change; nil after a change.
func changeError(a login.ChangeAnswer) *Error {
	switch a.Result {
	case login.ChangeOK:
		return nil
	case login.ChangeNoSession:
		return errCode(CodeSessionExpired, "the session has ended")
	case login.ChangeManaged:
		return errCode(CodeCredentialsManaged, "the password is set by root on the box")
	case login.ChangeNoLogin:
		return errCode(CodeNotConfigured, "no login is set on this box")
	case login.ChangeBadCurrent:
		return errCode(CodeBadCredentials, "wrong current password")
	case login.ChangeLocked:
		return &Error{Code: CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: ceilSeconds(a.Retry)}
	case login.ChangeBusy:
		return &Error{Code: CodeRateLimited, Detail: "another password check is running", RetryAfterS: ceilSeconds(a.Retry)}
	}
	return errCode(CodeUnavailable, "the new password could not be stored")
}
