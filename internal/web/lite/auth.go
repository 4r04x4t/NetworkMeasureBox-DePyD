package lite

import (
	"net/netip"
	"time"
)

// Auth is the login the server asks on every request (package S-01r, brief docs/briefs/S-01r.md
// 4.2): internal/web/login is the one implementation. The server keeps no session itself; it
// passes the cookie's value and the login form's password and writes what comes back. Every
// method must be safe from any goroutine and must not wait for the daemon's loop.
type Auth interface {
	// Check reports whether token names a live session (and counts it as used).
	Check(token string) bool
	// Login tries password for a peer. The password's bytes may be cleared by the call.
	Login(peer netip.Addr, password []byte) LoginAnswer
	// Logout ends the session of token, if there is one.
	Logout(token string)
	// Confirm checks the password again for the live session of token (package RT-WEB-2): the
	// answers of Login, with no token on LoginOK, and LoginNoSession when token names no live
	// session. A failure counts like a failed login. The password's bytes may be cleared.
	Confirm(peer netip.Addr, token string, password []byte) LoginAnswer
}

// LoginAnswer is the outcome of one login try.
type LoginAnswer struct {
	Result string        // one of the Login* codes
	Token  string        // with LoginOK: the cookie's value
	MaxAge time.Duration // with LoginOK: the session's absolute life
	Retry  time.Duration // with LoginLocked and LoginBusy: when to try again
}

// The outcomes of a login try; they go to the client as codes, never as text.
const (
	LoginOK          = "ok"
	LoginFailed      = "failed"      // wrong password
	LoginLocked      = "locked"      // too many failures: wait Retry
	LoginBusy        = "busy"        // another login is being checked, or the spacing of hashes
	LoginNoLogin     = "no_login"    // the login file is gone or refused
	LoginUnavailable = "unavailable" // no random token could be made
	LoginNoSession   = "no_session"  // Confirm: the token names no live session
)

// CookieName is the session cookie's name; any other cookie is ignored.
const CookieName = "nmb_s"

// AuthStats are the login's figures for the status record: counts since the start, the live
// sessions, and how long the last password check took (0: none yet).
type AuthStats struct {
	OK, Failed, Locked int64
	Sessions           int
	LastHashMs         int64
}
