//go:build !router

package login

import (
	"net/netip"
	"time"

	"nmb/internal/web/lite"
)

// The general login's tries and sessions (brief S-01h D4, D5, D10). Same limiter, table and
// figures as the router's Login; the differences are the source order (source.go), the factory
// default with its length bypass, and the must-change mark of a session opened under it.

// Login tries a password without the factory default (lite.Auth): a caller that cannot say
// where the request came from never gets the default (fail closed). password is cleared.
func (g *General) Login(peer netip.Addr, password []byte) lite.LoginAnswer {
	return g.attempt(peer, password, true, false)
}

// LoginFrom tries a password; allowDefault says the request meets D5(a) (trusted network and
// an accepted peer), so that admin is taken in state default. A default try that does not meet
// it costs one hash and counts as a wrong password. password is cleared before it returns.
func (g *General) LoginFrom(peer netip.Addr, password []byte, allowDefault bool) lite.LoginAnswer {
	return g.attempt(peer, password, true, allowDefault)
}

// Confirm checks the password again for a live session, without the default (lite.Auth).
func (g *General) Confirm(peer netip.Addr, token string, password []byte) lite.LoginAnswer {
	if !g.Check(token) {
		clear(password)
		return lite.LoginAnswer{Result: lite.LoginNoSession}
	}
	return g.attempt(peer, password, false, false)
}

// attempt is one password try, the router's attempt with the general source order.
func (g *General) attempt(peer netip.Addr, password []byte, open, allowDefault bool) lite.LoginAnswer {
	defer clear(password)
	l := g.l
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
	st := g.read()
	ok := g.verify(st, password, allowDefault)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.lim.hashing, l.lim.lastHash, l.lim.hashed = false, now, true
	g.note(st, now)
	if st.src == SourceRefused {
		return lite.LoginAnswer{Result: lite.LoginNoLogin}
	}
	if !ok {
		l.stats.Failed++
		l.lim.failed(key, now)
		return lite.LoginAnswer{Result: lite.LoginFailed}
	}
	l.lim.succeeded(key)
	if !open {
		return lite.LoginAnswer{Result: lite.LoginOK}
	}
	return g.open(now, st.src == SourceDefault)
}

// verify checks password against the state's hash, outside the lock. The default is checked
// with one hash for any length 1..MaxPassword (no length oracle, D4); a file's hash only within
// MinPassword..MaxPassword, as the router does.
func (g *General) verify(st state, password []byte, allowDefault bool) bool {
	switch st.src {
	case SourceRefused:
		return false
	case SourceDefault:
		if len(password) == 0 || len(password) > MaxPassword {
			return false
		}
		return g.hash(defaultHash(), password) && allowDefault
	}
	if len(password) < MinPassword || len(password) > MaxPassword {
		return false
	}
	return g.hash(st.hash, password)
}

// hash runs one password check and records how long it took.
func (g *General) hash(h Hash, password []byte) bool {
	g.hashes.Add(1)
	start := g.l.now()
	ok := h.Verify(password)
	ms := (g.l.now() - start).Milliseconds()
	g.l.mu.Lock()
	g.l.stats.LastHashMs = max(ms, 1)
	g.l.mu.Unlock()
	return ok
}

// open makes a session and marks it must-change when it was opened in state default. Called
// with l.mu held.
func (g *General) open(now time.Duration, mustChange bool) lite.LoginAnswer {
	ans := g.l.open(now)
	if ans.Result != lite.LoginOK {
		return ans
	}
	sum, _ := tokenSum(ans.Token)
	if i := g.l.sessions.find(sum, now); i >= 0 {
		g.must[i], g.mustSum[i] = mustChange, sum
	}
	return ans
}

// Check reports whether token names a live session and counts it as used (lite.Auth).
func (g *General) Check(token string) bool {
	_, ok := g.slotOf(token, true)
	return ok
}

// MustChange reports whether token names a live session opened under the factory default
// (D4): such a session may only read itself, log out and change the password. It does not
// count as a use.
func (g *General) MustChange(token string) bool {
	sum, ok := tokenSum(token)
	l := g.l
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	g.recheckGeneral(now)
	if !ok {
		return false
	}
	i := l.sessions.find(sum, now)
	return i >= 0 && g.must[i] && g.mustSum[i] == sum
}

// slotOf is the slot of a live session of token after the files were looked at again when due;
// use marks it as used.
func (g *General) slotOf(token string, use bool) (int, bool) {
	sum, ok := tokenSum(token)
	l := g.l
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	g.recheckGeneral(now)
	if !ok {
		return -1, false
	}
	i := l.sessions.find(sum, now)
	if i < 0 {
		return -1, false
	}
	if use {
		l.sessions.slots[i].last = now
	}
	return i, true
}

// Logout ends the session of token (lite.Auth).
func (g *General) Logout(token string) { g.l.Logout(token) }

// Left is the time until the session of token ends by its absolute limit.
func (g *General) Left(token string) (time.Duration, bool) { return g.l.Left(token) }

// Stats are the figures for the status record.
func (g *General) Stats() lite.AuthStats { return g.l.Stats() }
