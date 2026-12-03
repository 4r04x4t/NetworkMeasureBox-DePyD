//go:build !router

package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"

	"nmb/internal/web/lite"
)

// The session seams an area's handler gets (brief S-02 section 9, prerequisite P3; orchestrator
// design 2026-12-03): a password re-check bound to the request's own session, and an opaque key
// per session. The raw session token never reaches an area: Confirm is a closure over it, and the
// key is an HMAC of the token under a random key made once per process, so it cannot be turned
// back into the token, is the same for every request of one session, and changes at each start.

// sessionKeyLen is the length of the per-process HMAC key in bytes.
const sessionKeyLen = 32

// newSessionSecret makes the per-process key of SessionKey (crypto/rand does not fail on Linux).
func newSessionSecret() [sessionKeyLen]byte {
	var k [sessionKeyLen]byte
	_, _ = rand.Read(k[:])
	return k
}

// sessionKeyOf is the opaque key of the session of token: base64url of HMAC-SHA256.
func (s *Server) sessionKeyOf(token string) string {
	m := hmac.New(sha256.New, s.sessSecret[:])
	_, _ = m.Write([]byte(token))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// bindSession gives the request its session seams; nothing when the request has no live session.
func (s *Server) bindSession(r *Request, x *exchange) {
	if !x.session || x.token == "" {
		return
	}
	token, peer, auth := x.token, x.peer, s.cfg.Auth
	r.key = s.sessionKeyOf(token)
	r.confirm = func(pw []byte) lite.LoginAnswer { return auth.Confirm(peer, token, pw) }
}

// Confirm checks pw again for this request's session through the login (SessionAuth.Confirm):
// the login's answers, a wrong password counted as a failed login of the peer, and
// lite.LoginNoSession when the request has no live session. pw is cleared before it returns.
func (r *Request) Confirm(pw []byte) lite.LoginAnswer {
	if r.confirm == nil {
		clear(pw)
		return lite.LoginAnswer{Result: lite.LoginNoSession}
	}
	return r.confirm(pw)
}

// SessionKey is an opaque key of the request's session, equal for every request of one session
// while the process runs and never the session token; "" without a live session.
func (r *Request) SessionKey() string { return r.key }
