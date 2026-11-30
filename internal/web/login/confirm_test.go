package login

import (
	"testing"

	"nmb/internal/web/lite"
)

// Package RT-WEB-2, brief D9: the password again for a settings change.

func (b *bed) confirm(token, pw string) lite.LoginAnswer {
	b.clk.Advance(hashSpacing)
	return b.l.Confirm(peerA, token, []byte(pw))
}

// TestConfirmMakesNoSession (RTWEB2-R9): a right password for a live session is ok, with no
// token and no new session; the session it was asked for stays.
func TestConfirmMakesNoSession(t *testing.T) {
	b := newBed(t)
	token := b.session()
	before := b.l.Stats()
	a := b.confirm(token, testPassword)
	after := b.l.Stats()
	if a.Result != lite.LoginOK || a.Token != "" || a.MaxAge != 0 {
		t.Fatalf("confirm: %+v", a)
	}
	if after.Sessions != 1 || after.OK != before.OK || !b.l.Check(token) {
		t.Errorf("stats before %+v after %+v", before, after)
	}
}

// TestConfirmNeedsALiveSession (RTWEB2-R9, attack 2): without a live session the password is not
// even hashed: no token, a made-up one, a logged-out one and an expired one are no_session, and
// count as nothing.
func TestConfirmNeedsALiveSession(t *testing.T) {
	b := newBed(t)
	token := b.session()
	other := b.session()
	b.l.Logout(other)
	hashed := b.l.Stats().LastHashMs
	b.l.mu.Lock()
	b.l.stats.LastHashMs = 0
	b.l.mu.Unlock()
	for _, tok := range []string{"", "zz", other, token[:63] + "x"} {
		if a := b.confirm(tok, testPassword); a.Result != lite.LoginNoSession {
			t.Errorf("token %q: %+v", tok, a)
		}
	}
	b.clk.Advance(IdleExpiry)
	if a := b.confirm(token, testPassword); a.Result != lite.LoginNoSession {
		t.Errorf("expired session: %+v", a)
	}
	if st := b.l.Stats(); st.LastHashMs != 0 || st.Failed != 0 || hashed == 0 {
		t.Errorf("a refused confirm hashed or counted: %+v", st)
	}
}

// TestConfirmCountsInTheLimiter (RTWEB2-R9, attack 3): a wrong password of a confirm is a login
// failure of that source: the fourth try is locked, for confirms and for logins alike, and a
// refused try does not hash; a right one clears the source.
func TestConfirmCountsInTheLimiter(t *testing.T) {
	b := newBed(t)
	token := b.session()
	for i := range freeTries {
		if a := b.confirm(token, "wrong-password-1"); a.Result != lite.LoginFailed {
			t.Fatalf("try %d: %+v", i, a)
		}
	}
	if a := b.confirm(token, testPassword); a.Result != lite.LoginLocked || a.Retry <= 0 {
		t.Fatalf("the fourth try: %+v", a)
	}
	if a := b.l.Login(peerA, []byte(testPassword)); a.Result != lite.LoginLocked {
		t.Fatalf("a login of the locked source: %+v", a)
	}
	if st := b.l.Stats(); st.Failed != freeTries || st.Locked != 2 {
		t.Errorf("stats %+v", st)
	}
	b.clk.Advance(firstWait)
	if a := b.confirm(token, testPassword); a.Result != lite.LoginOK {
		t.Fatalf("after the wait: %+v", a)
	}
	if a := b.confirm(token, "wrong-password-1"); a.Result != lite.LoginFailed {
		t.Fatalf("a failure after a success starts at one again: %+v", a)
	}
	if a := b.confirm(token, testPassword); a.Result != lite.LoginOK {
		t.Fatalf("one failure does not lock: %+v", a)
	}
}

// TestConfirmClearsThePassword: the caller's bytes are zero after every outcome.
func TestConfirmClearsThePassword(t *testing.T) {
	b := newBed(t)
	token := b.session()
	for _, tok := range []string{token, ""} {
		pw := []byte(testPassword)
		b.clk.Advance(hashSpacing)
		b.l.Confirm(peerA, tok, pw)
		for _, c := range pw {
			if c != 0 {
				t.Fatalf("token %q: the password was not cleared", tok)
			}
		}
	}
}
