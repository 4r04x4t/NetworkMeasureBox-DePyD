package login

import (
	"bytes"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/lite"
)

func TestMain(m *testing.M) { host.Main(m) }

const testPassword = "correct horse battery"

// seq is a random source for the tests: each buffer is the next count, never the same twice.
type seq struct{ n byte }

func (s *seq) read(p []byte) error {
	s.n++
	for i := range p {
		p[i] = s.n ^ byte(i)
	}
	return nil
}

type bed struct {
	t    *testing.T
	clk  *fake.FakeClock
	path string
	own  Owner
	l    *Login
	rnd  *seq
}

func self() Owner { return Owner{UID: os.Getuid(), GID: os.Getgid()} }

func newBed(t *testing.T) *bed {
	t.Helper()
	b := &bed{t: t, clk: fake.New(time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil), path: filepath.Join(t.TempDir(), "web-login"), own: self(), rnd: &seq{}}
	b.setPassword(testPassword)
	l, err := New(Config{Clock: b.clk, Path: b.path, Owner: b.own, Random: b.rnd.read})
	if err != nil {
		t.Fatal(err)
	}
	b.l = l
	if !l.Ready() {
		t.Fatalf("not ready: %s", l.FileReason())
	}
	return b
}

func (b *bed) setPassword(pw string) {
	b.t.Helper()
	h, err := NewHash([]byte(pw), minIterations, (&seq{n: byte(len(pw))}).read) // #nosec G115 -- a test password, under 256 bytes
	if err != nil {
		b.t.Fatal(err)
	}
	if err := WriteFile(b.path, h.Format(), b.own); err != nil {
		b.t.Fatal(err)
	}
}

var peerA = netip.MustParseAddr("192.0.2.20")

// try is one login after the global spacing has passed.
func (b *bed) try(peer netip.Addr, pw string) lite.LoginAnswer {
	b.clk.Advance(hashSpacing)
	return b.l.Login(peer, []byte(pw))
}

func (b *bed) session() string {
	b.t.Helper()
	a := b.try(peerA, testPassword)
	if a.Result != lite.LoginOK || len(a.Token) != 2*TokenLen || a.MaxAge != AbsoluteExpiry {
		b.t.Fatalf("login: %+v", a)
	}
	return a.Token
}

// TestHashFormatRoundTrip (R2): the file's line parses back; the cost is in the file.
func TestHashFormatRoundTrip(t *testing.T) {
	h, err := NewHash([]byte(testPassword), Iterations, (&seq{}).read)
	if err != nil {
		t.Fatal(err)
	}
	line := h.Format()
	if !bytes.HasPrefix(line, []byte("pbkdf2-sha256$40000$")) || len(line) > MaxFileSize {
		t.Fatalf("line %q", line)
	}
	back, err := ParseHash(line)
	if err != nil || !back.Verify([]byte(testPassword)) || back.Verify([]byte(testPassword+"x")) {
		t.Fatalf("parse: %v", err)
	}
	for _, bad := range []string{"", "pbkdf2-sha256$40000$", "pbkdf2-sha1$40000$AAAAAAAAAAAAAAAAAAAAAA$" + strings.Repeat("A", 43),
		"pbkdf2-sha256$9999$AAAAAAAAAAAAAAAAAAAAAA$" + strings.Repeat("A", 43), "pbkdf2-sha256$1000001$AAAAAAAAAAAAAAAAAAAAAA$" + strings.Repeat("A", 43),
		"pbkdf2-sha256$040000$AAAAAAAAAAAAAAAAAAAAAA$" + strings.Repeat("A", 43), "pbkdf2-sha256$40000$AAAA$" + strings.Repeat("A", 43),
		"pbkdf2-sha256$40000$AAAAAAAAAAAAAAAAAAAAAA$" + strings.Repeat("A", 42)} {
		if _, err := ParseHash([]byte(bad)); ReasonOf(err) != ReasonFormat {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := NewHash([]byte("short"), Iterations, (&seq{}).read); err == nil {
		t.Error("a password under 10 bytes was hashed")
	}
	if _, err := NewHash([]byte(testPassword), Iterations, func([]byte) error { return errors.New("no random") }); err == nil {
		t.Error("a hash without random salt was made")
	}
}

// TestLoginFileModeAndOwner (R2, D3): only a regular file of the owner, no bit beyond 0640, at
// most 256 bytes, opened without following a link.
func TestLoginFileModeAndOwner(t *testing.T) {
	b := newBed(t)
	check := func(what, want string, o Owner) {
		t.Helper()
		if _, _, err := ReadFile(b.path, o); ReasonOf(err) != want {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}
	check("as written", "", b.own)
	if st, err := os.Stat(b.path); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("written mode %v", st.Mode())
	}
	check("another owner", ReasonOwner, Owner{UID: b.own.UID + 1, GID: b.own.GID})
	check("another group", ReasonOwner, Owner{UID: b.own.UID, GID: b.own.GID + 1})
	for _, m := range []os.FileMode{0o644, 0o660, 0o641, 0o740} {
		_ = os.Chmod(b.path, m) // #nosec G302 -- the refused modes under test
		check("mode "+m.String(), ReasonMode, b.own)
	}
	_ = os.Chmod(b.path, 0o600)
	check("mode 0600", "", b.own)
	link := b.path + ".link"
	_ = os.Symlink(b.path, link)
	if _, _, err := ReadFile(link, b.own); err == nil {
		t.Error("a link was followed")
	}
	big := filepath.Join(t.TempDir(), "big")
	_ = os.WriteFile(big, bytes.Repeat([]byte("a"), MaxFileSize+1), 0o600)
	if _, _, err := ReadFile(big, b.own); ReasonOf(err) != ReasonSize {
		t.Errorf("big: %v", err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if syscall.Mkfifo(fifo, 0o600) == nil {
		if _, _, err := ReadFile(fifo, b.own); ReasonOf(err) != ReasonMode {
			t.Errorf("fifo: %v", err)
		}
	}
	if _, _, err := ReadFile(t.TempDir(), b.own); ReasonOf(err) != ReasonMode {
		t.Errorf("folder: %v", err)
	}
	if _, _, err := ReadFile(b.path+".none", b.own); ReasonOf(err) != ReasonMissing {
		t.Errorf("missing: %v", err)
	}
}

// TestBadLoginFileIsNoLogin (R10): a missing or refused file: not Ready, and a login try is
// no_login, without a hash.
func TestBadLoginFileIsNoLogin(t *testing.T) {
	b := newBed(t)
	_ = os.Chmod(b.path, 0o644) // #nosec G302 -- the refused mode under test
	if b.l.Ready() || b.l.FileReason() != ReasonMode {
		t.Fatal("a world-readable file was taken")
	}
	if a := b.try(peerA, testPassword); a.Result != lite.LoginNoLogin {
		t.Fatalf("%+v", a)
	}
	_ = os.Remove(b.path)
	if b.l.Ready() || b.l.FileReason() != ReasonMissing {
		t.Fatal("ready without a file")
	}
}

// TestSessionsBasics (R3): a right password gives a token that Check takes; a wrong one
// gives none; the table keeps the token's digest, never the token.
func TestSessionsBasics(t *testing.T) {
	b := newBed(t)
	if a := b.try(peerA, "wrong password!"); a.Result != lite.LoginFailed || a.Token != "" {
		t.Fatalf("wrong: %+v", a)
	}
	tok := b.session()
	if !b.l.Check(tok) || b.l.Check(strings.Repeat("0", 64)) || b.l.Check("") || b.l.Check(strings.ToUpper(tok)) {
		t.Fatal("Check is wrong")
	}
	raw, _ := hex.DecodeString(tok)
	for _, s := range b.l.sessions.slots {
		if bytes.Contains(s.sum[:], raw[:8]) {
			t.Fatal("the table holds the token")
		}
	}
	if s := b.l.Stats(); s.OK != 1 || s.Failed != 1 || s.Sessions != 1 || s.LastHashMs < 1 {
		t.Fatalf("stats %+v", s)
	}
}

// TestIdleExpiry (R3, attack "expired sessions"): 30 min without use ends a session; use
// keeps it.
func TestIdleExpiry(t *testing.T) {
	b := newBed(t)
	tok := b.session()
	b.clk.Advance(IdleExpiry - time.Second)
	if !b.l.Check(tok) {
		t.Fatal("ended before its idle time")
	}
	b.clk.Advance(IdleExpiry - time.Second)
	if !b.l.Check(tok) {
		t.Fatal("use did not keep it")
	}
	b.clk.Advance(IdleExpiry)
	if b.l.Check(tok) {
		t.Fatal("an idle session lives on")
	}
}

// TestAbsoluteExpiry (R3): 12 h end a session whatever its use. Every step is shorter than the
// idle time, so only the absolute limit can end it: alive 1 s before 12 h, dead 1 s after.
func TestAbsoluteExpiry(t *testing.T) {
	b := newBed(t)
	tok := b.session()
	step := IdleExpiry / 2
	el := time.Duration(0)
	for ; el+step < AbsoluteExpiry; el += step {
		b.clk.Advance(step)
		if !b.l.Check(tok) {
			t.Fatalf("ended after %v", el+step)
		}
	}
	b.clk.Advance(AbsoluteExpiry - el - time.Second)
	if !b.l.Check(tok) {
		t.Fatal("ended 1 s before 12 h")
	}
	b.clk.Advance(2 * time.Second)
	if b.l.Check(tok) {
		t.Fatal("lives past 12 h")
	}
}

// TestSuccessResetsLimiter (R4): a right password clears the source's failures: 2 failures, a
// success, then 3 more failures are all free; only the 4th try after the success is locked.
func TestSuccessResetsLimiter(t *testing.T) {
	b := newBed(t)
	for i := range 2 {
		if a := b.try(peerA, "wrong password!"); a.Result != lite.LoginFailed {
			t.Fatalf("failure %d: %+v", i, a)
		}
	}
	if a := b.try(peerA, testPassword); a.Result != lite.LoginOK {
		t.Fatalf("success: %+v", a)
	}
	for i := range freeTries {
		if a := b.try(peerA, "wrong password!"); a.Result != lite.LoginFailed {
			t.Fatalf("failure %d after the success (no reset): %+v", i, a)
		}
	}
	if a := b.try(peerA, testPassword); a.Result != lite.LoginLocked {
		t.Fatalf("after 3 failures: %+v", a)
	}
}

// TestTableFullEvictsOldest (R3): the 9th session ends the oldest; the table stays 8.
func TestTableFullEvictsOldest(t *testing.T) {
	b := newBed(t)
	var toks []string
	for range MaxSessions + 1 {
		toks = append(toks, b.session())
	}
	if b.l.Check(toks[0]) {
		t.Fatal("the oldest session lives on")
	}
	for _, tok := range toks[1:] {
		if !b.l.Check(tok) {
			t.Fatal("a newer session was ended")
		}
	}
	if b.l.Stats().Sessions != MaxSessions {
		t.Fatal("table over its size")
	}
}

// TestLogoutEndsSession (R3).
func TestLogoutEndsSession(t *testing.T) {
	b := newBed(t)
	tok, other := b.session(), b.session()
	b.l.Logout(tok)
	b.l.Logout("junk")
	if b.l.Check(tok) || !b.l.Check(other) {
		t.Fatal("logout ended the wrong session")
	}
}

// TestFixation (attack "fixation"): a token the client brings is never adopted: a login always
// gives a new one, and a token never issued is not live.
func TestFixation(t *testing.T) {
	b := newBed(t)
	chosen := strings.Repeat("ab", TokenLen)
	if b.l.Check(chosen) {
		t.Fatal("a chosen token is live")
	}
	tok := b.session()
	if tok == chosen || b.l.Check(chosen) {
		t.Fatal("the chosen token was adopted")
	}
	if tok2 := b.session(); tok2 == tok {
		t.Fatal("two logins gave the same token")
	}
}

// TestTokenRandomFailure (D2): no random bytes, no session; never a fallback.
func TestTokenRandomFailure(t *testing.T) {
	b := newBed(t)
	b.l.cfg.Random = func([]byte) error { return errors.New("getrandom refused") }
	if a := b.try(peerA, testPassword); a.Result != lite.LoginUnavailable || a.Token != "" {
		t.Fatalf("%+v", a)
	}
}

// TestPasswordChangeEndsSessions (D3): a new file content ends every session, at the next
// login try or at the next check after recheckEvery; a removed file too.
func TestPasswordChangeEndsSessions(t *testing.T) {
	b := newBed(t)
	tok := b.session()
	b.setPassword("another password")
	b.clk.Advance(recheckEvery)
	if b.l.Check(tok) {
		t.Fatal("the old password's session lives on")
	}
	tok = b.session2("another password")
	_ = os.Remove(b.path)
	b.clk.Advance(recheckEvery)
	if b.l.Check(tok) {
		t.Fatal("a session lives on without a login file")
	}
	if a := b.try(peerA, "another password"); a.Result != lite.LoginNoLogin {
		t.Fatalf("%+v", a)
	}
}

func (b *bed) session2(pw string) string {
	b.t.Helper()
	a := b.try(peerA, pw)
	if a.Result != lite.LoginOK {
		b.t.Fatalf("login: %+v", a)
	}
	return a.Token
}

// TestLockoutPerSource (R4, attack "brute force"): three free failures, then 2 s doubling to
// 15 min; a locked try is not hashed; another source is not touched; an IPv6 /64 is one source.
func TestLockoutPerSource(t *testing.T) {
	b := newBed(t)
	for i := range freeTries {
		if a := b.try(peerA, "wrong password!"); a.Result != lite.LoginFailed {
			t.Fatalf("try %d: %+v", i, a)
		}
	}
	waits := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
	for _, w := range waits {
		a := b.l.Login(peerA, []byte(testPassword))
		if a.Result != lite.LoginLocked || a.Retry > w || a.Retry <= w-hashSpacing {
			t.Fatalf("want locked for about %v: %+v", w, a)
		}
		b.clk.Advance(w)
		if a := b.l.Login(peerA, []byte("wrong password!")); a.Result != lite.LoginFailed {
			t.Fatalf("after the wait: %+v", a)
		}
	}
	if a := b.try(netip.MustParseAddr("192.0.2.21"), testPassword); a.Result != lite.LoginOK {
		t.Fatalf("another source was locked: %+v", a)
	}
	// the right password while locked is refused before the file is read (a refused file would
	// answer no_login) and so before any hash
	_ = os.Chmod(b.path, 0o644) // #nosec G302 -- the refused mode under test
	if a := b.l.Login(peerA, []byte(testPassword)); a.Result != lite.LoginLocked {
		t.Fatalf("right password while locked: %+v", a)
	}
	_ = os.Chmod(b.path, 0o640) // #nosec G302 -- the login file's own mode
	// IPv6: two addresses of one /64 share the count
	v6a, v6b := netip.MustParseAddr("2001:db8:1:1::1"), netip.MustParseAddr("2001:db8:1:1::2")
	for range freeTries {
		b.try(v6a, "wrong password!")
	}
	if a := b.l.Login(v6b, []byte(testPassword)); a.Result != lite.LoginLocked {
		t.Fatalf("same /64: %+v", a)
	}
	if a := b.try(netip.MustParseAddr("2001:db8:1:2::1"), testPassword); a.Result != lite.LoginOK {
		t.Fatalf("another /64: %+v", a)
	}
}

// TestLockoutCap (R4): the wait does not pass 15 min, and an hour without failure forgets.
func TestLockoutCap(t *testing.T) {
	b := newBed(t)
	for range 20 {
		b.clk.Advance(maxWait)
		b.l.Login(peerA, []byte("wrong password!"))
	}
	a := b.l.Login(peerA, []byte(testPassword))
	if a.Result != lite.LoginLocked || a.Retry > maxWait {
		t.Fatalf("%+v", a)
	}
	b.clk.Advance(forgetAfter)
	if a := b.l.Login(peerA, []byte(testPassword)); a.Result != lite.LoginOK {
		t.Fatalf("after an hour: %+v", a)
	}
}

// TestGlobalLimit (R4): 20 failures in 10 min from many sources pause every login 60 s.
func TestGlobalLimit(t *testing.T) {
	b := newBed(t)
	for i := range globalFailures {
		peer := netip.AddrFrom4([4]byte{203, 0, 113, byte(i + 1)}) // #nosec G115 -- i < globalFailures (20)
		if a := b.try(peer, "wrong password!"); a.Result != lite.LoginFailed {
			t.Fatalf("try %d: %+v", i, a)
		}
	}
	a := b.try(netip.MustParseAddr("198.51.100.1"), testPassword)
	if a.Result != lite.LoginLocked || a.Retry > globalPause {
		t.Fatalf("no global pause: %+v", a)
	}
	b.clk.Advance(globalPause)
	if a := b.l.Login(netip.MustParseAddr("198.51.100.1"), []byte(testPassword)); a.Result != lite.LoginOK {
		t.Fatalf("after the pause: %+v", a)
	}
}

// TestOneHashAtATime (M1): while one password is checked, another try is busy and not hashed;
// hashes are at least 1 s apart.
func TestOneHashAtATime(t *testing.T) {
	b := newBed(t)
	b.l.mu.Lock()
	b.l.lim.hashing = true
	b.l.mu.Unlock()
	if a := b.try(peerA, testPassword); a.Result != lite.LoginBusy || a.Retry <= 0 {
		t.Fatalf("while hashing: %+v", a)
	}
	b.l.mu.Lock()
	b.l.lim.hashing = false
	b.l.mu.Unlock()
	if a := b.try(peerA, testPassword); a.Result != lite.LoginOK {
		t.Fatalf("%+v", a)
	}
	if a := b.l.Login(peerA, []byte(testPassword)); a.Result != lite.LoginBusy {
		t.Fatalf("a second hash within 1 s: %+v", a)
	}
}

// TestBackoffOnDaemonClock (R4): a step of the wall clock changes no wait.
func TestBackoffOnDaemonClock(t *testing.T) {
	b := newBed(t)
	for range freeTries {
		b.try(peerA, "wrong password!")
	}
	b.clk.StepWall(24 * time.Hour)
	if a := b.l.Login(peerA, []byte(testPassword)); a.Result != lite.LoginLocked {
		t.Fatalf("a wall step ended the lockout: %+v", a)
	}
}

// TestPasswordCleared: the password's bytes are cleared by Login.
func TestPasswordCleared(t *testing.T) {
	b := newBed(t)
	pw := []byte(testPassword)
	b.clk.Advance(hashSpacing)
	b.l.Login(peerA, pw)
	if !bytes.Equal(pw, make([]byte, len(pw))) {
		t.Fatal("the password was left in its buffer")
	}
}

// TestNoSecretInErrors (R9): no error or reason of the file carries a byte of it.
func TestNoSecretInErrors(t *testing.T) {
	b := newBed(t)
	raw, _ := os.ReadFile(b.path)                     // #nosec G304 -- the test's own file in t.TempDir
	_ = os.WriteFile(b.path, append(raw, 'x'), 0o640) // #nosec G306 G703 -- the test's own file in t.TempDir
	_, _, err := ReadFile(b.path, b.own)
	if err == nil || strings.Contains(err.Error(), string(raw[20:30])) {
		t.Fatalf("%v", err)
	}
}
