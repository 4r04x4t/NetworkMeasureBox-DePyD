// Package login is the router Web UI's login (package S-01r, brief docs/briefs/S-01r.md): one
// owner password, kept as a PBKDF2-HMAC-SHA256 hash in a file the daemon reads and cannot
// write; sessions as random tokens in a fixed table; a lockout per source and a global one. It
// implements routerd's WebLogin (Ready) and lite's Auth.
//
// The password and the tokens are never logged, never in an error text and never in a record:
// the package returns codes and counts only.
package login

import (
	"encoding/hex"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/web/lite"
	"nmb/internal/web/login/pbkdf2"
)

// recheckEvery: a session check reads the file again at most this often, so a changed or
// removed password ends the sessions without a login try.
const recheckEvery = 10 * time.Second

// Config is everything the login uses.
type Config struct {
	Clock clock.Clock
	// Path is the login file (/etc/nmb/web-login on the router).
	Path string
	// Owner is who must own the file (root and the group nmb on the router).
	Owner Owner
	// Random fills a buffer with the kernel's random bytes (kernrand.Read on the router).
	Random func([]byte) error
}

// Login is one login; New makes it.
type Login struct {
	cfg       Config
	mu        sync.Mutex
	sessions  table
	lim       limiter
	seen      [pbkdf2.Size]byte // digest of the file's content last read
	seenSet   bool
	checked   bool          // checkedAt is set
	checkedAt time.Duration // the file's last read by a session check
	base      clock.Mono    // the login's time 0 (now)
	stats     lite.AuthStats
}

// New checks the configuration.
func New(cfg Config) (*Login, error) {
	if cfg.Clock == nil || cfg.Path == "" || cfg.Random == nil {
		return nil, errors.New("login: clock, path and random source are required")
	}
	return &Login{cfg: cfg, base: cfg.Clock.Mono()}, nil
}

// now is the monotonic time since the login was made.
func (l *Login) now() time.Duration { return l.cfg.Clock.Mono().Sub(l.base) }

// Ready reports whether the login file is there and valid (owner decision A: the port opens
// only then). Its reason is FileReason.
func (l *Login) Ready() bool { return l.FileReason() == "" }

// FileReason is why the login file is not taken ("" when it is): a code, never its content.
func (l *Login) FileReason() string {
	_, raw, err := ReadFile(l.cfg.Path, l.cfg.Owner)
	if err != nil {
		return ReasonOf(err)
	}
	l.mu.Lock()
	l.noteFile(raw, l.now())
	l.mu.Unlock()
	return ""
}

// noteFile records the file's content; a content other than the last one ends every session
// (a password change logs everyone out). Called with mu held.
func (l *Login) noteFile(raw []byte, now time.Duration) {
	sum := pbkdf2.Sum256(raw)
	if l.seenSet && sum != l.seen {
		l.sessions.clearAll()
	}
	l.seen, l.seenSet, l.checked, l.checkedAt = sum, true, true, now
}

// Login tries a password (lite.Auth). password is cleared before it returns.
func (l *Login) Login(peer netip.Addr, password []byte) lite.LoginAnswer {
	return l.attempt(peer, password, true)
}

// Confirm checks the password again for a live session (lite.Auth; package RT-WEB-2, brief D9):
// the same path as a login (the limiter per source and the global one, one hash at a time), and
// no new session. A wrong password counts as a login failure of that source; a token that names
// no live session is answered without a hash. password is cleared before it returns.
func (l *Login) Confirm(peer netip.Addr, token string, password []byte) lite.LoginAnswer {
	if !l.Check(token) {
		clear(password)
		return lite.LoginAnswer{Result: lite.LoginNoSession}
	}
	return l.attempt(peer, password, false)
}

// attempt is one password try; open makes a session after a right one.
func (l *Login) attempt(peer netip.Addr, password []byte, open bool) lite.LoginAnswer {
	defer clear(password)
	key := sourceKey(peer)
	l.mu.Lock()
	if wait, locked := l.lim.wait(key, l.now()); wait > 0 {
		defer l.mu.Unlock()
		if locked {
			l.stats.Locked++
			return lite.LoginAnswer{Result: lite.LoginLocked, Retry: wait}
		}
		return lite.LoginAnswer{Result: lite.LoginBusy, Retry: wait}
	}
	l.lim.hashing = true
	l.mu.Unlock()
	ok, raw, err := l.verify(password)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.lim.hashing, l.lim.lastHash, l.lim.hashed = false, now, true
	if err != nil {
		l.sessions.clearAll()
		l.seenSet = false
		return lite.LoginAnswer{Result: lite.LoginNoLogin}
	}
	l.noteFile(raw, now)
	if !ok {
		l.stats.Failed++
		l.lim.failed(key, now)
		return lite.LoginAnswer{Result: lite.LoginFailed}
	}
	l.lim.succeeded(key)
	if !open {
		return lite.LoginAnswer{Result: lite.LoginOK}
	}
	return l.open(now)
}

// verify reads the file and checks the password against it, outside the lock (the hash takes
// about 0.6 s on the router). A password outside the allowed lengths is not hashed.
func (l *Login) verify(password []byte) (bool, []byte, error) {
	h, raw, err := ReadFile(l.cfg.Path, l.cfg.Owner)
	if err != nil {
		return false, nil, err
	}
	if len(password) < MinPassword || len(password) > MaxPassword {
		return false, raw, nil
	}
	start := l.now()
	ok := h.Verify(password)
	ms := (l.now() - start).Milliseconds()
	l.mu.Lock()
	l.stats.LastHashMs = max(ms, 1)
	l.mu.Unlock()
	return ok, raw, nil
}

// open makes a session after a right password. Called with mu held.
func (l *Login) open(now time.Duration) lite.LoginAnswer {
	var raw [TokenLen]byte
	if err := l.cfg.Random(raw[:]); err != nil {
		return lite.LoginAnswer{Result: lite.LoginUnavailable}
	}
	token := hex.EncodeToString(raw[:])
	sum := pbkdf2.Sum256(raw[:])
	clear(raw[:])
	l.sessions.add(sum, now)
	l.stats.OK++
	return lite.LoginAnswer{Result: lite.LoginOK, Token: token, MaxAge: AbsoluteExpiry}
}

// Check reports whether token names a live session, and counts it as used (lite.Auth).
func (l *Login) Check(token string) bool {
	sum, ok := tokenSum(token)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !l.checked || now-l.checkedAt >= recheckEvery {
		l.recheck(now)
	}
	if !ok {
		return false
	}
	i := l.sessions.find(sum, now)
	if i < 0 {
		return false
	}
	l.sessions.slots[i].last = now
	return true
}

// recheck reads the file again: gone or refused ends every session. Called with mu held.
func (l *Login) recheck(now time.Duration) {
	_, raw, err := ReadFile(l.cfg.Path, l.cfg.Owner)
	if err != nil {
		l.sessions.clearAll()
		l.seenSet, l.checkedAt = false, now
		return
	}
	l.noteFile(raw, now)
}

// Logout ends the session of token (lite.Auth).
func (l *Login) Logout(token string) {
	sum, ok := tokenSum(token)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.sessions.find(sum, l.now()); i >= 0 {
		l.sessions.slots[i] = slot{}
	}
}

// Stats are the figures for the status record.
func (l *Login) Stats() lite.AuthStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.stats
	s.Sessions = l.sessions.count(l.now())
	return s
}
