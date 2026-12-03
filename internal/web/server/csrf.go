//go:build !router

package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/url"
)

// CSRF (F-04e 4.4; brief D4; KF-0077, KF-0282), three layers on every POST:
//
//  1. the header X-NMB-CSRF carries the session's token (not for the login, which has no
//     session yet);
//  2. no cross-site browser marks: http.CrossOriginProtection reads Sec-Fetch-Site and Origin,
//     and an Origin that is present must also have this answer's scheme and the request's Host;
//  3. a body that is not empty is application/json (checked where the body is read).
//
// Layer 2 lets a request without both headers through, which is why layer 1 is always needed:
// Python passed such a POST (server.py 1414-1422).
//
// The token is HMAC-SHA256 keyed with the session's 32 random bytes over a fixed label, as 43
// base64url characters. It is bound to its session and ends with it, the server keeps nothing
// more than the login package's SHA-256 of the session, and knowing the token does not give
// the cookie.

const csrfLabel = "nmb-csrf/1"

func csrfToken(session []byte) string {
	mac := hmac.New(sha256.New, session)
	_, _ = mac.Write([]byte(csrfLabel))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// csrf checks layers 1 and 2 of a POST.
func (s *Server) csrf(x *exchange) *Error {
	if s.cop.Check(x.r) != nil || !originOK(x) {
		return errCode(CodeCrossOrigin, "the request carries cross-site marks")
	}
	if x.route.Role == RoleAnyone {
		return nil
	}
	sent := x.r.Header.Values(csrfHeader)
	raw, err := hex.DecodeString(x.token)
	if len(sent) != 1 || len(sent[0]) != cookieLen || !base64URL(sent[0]) || err != nil || !x.session {
		return errCode(CodeCSRF, "the CSRF token is missing or wrong")
	}
	want := csrfToken(raw)
	clear(raw)
	if subtle.ConstantTimeCompare([]byte(sent[0]), []byte(want)) != 1 {
		return errCode(CodeCSRF, "the CSRF token is missing or wrong")
	}
	return nil
}

// originOK: an Origin header, when present, is exactly this scheme and the request's Host
// (which passed the Host check).
func originOK(x *exchange) bool {
	origins := x.r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	u, err := url.Parse(origins[0])
	if len(origins) != 1 || err != nil {
		return false
	}
	scheme := "http"
	if x.r.TLS != nil {
		scheme = "https"
	}
	return u.Scheme == scheme && u.Host == x.r.Host && u.Path == "" && u.RawQuery == "" && u.User == nil
}

func base64URL(s string) bool {
	for _, c := range []byte(s) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !letter && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
