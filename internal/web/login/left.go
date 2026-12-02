//go:build !router

package login

import "time"

// Left is the time until the session of token ends by its absolute limit (AbsoluteExpiry
// after the login); false when token names no live session. It does not count as a use of the
// session and does not read the login file. Added for the general web server (package S-01g,
// brief D2), which answers expires_ts; the router build does not carry it, so its binary stays
// as it was.
func (l *Login) Left(token string) (time.Duration, bool) {
	sum, ok := tokenSum(token)
	if !ok {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	i := l.sessions.find(sum, now)
	if i < 0 {
		return 0, false
	}
	return AbsoluteExpiry - (now - l.sessions.slots[i].created), true
}
