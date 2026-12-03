//go:build !router

package login

import (
	"bytes"
	"encoding/base64"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/web/lite"
	"nmb/internal/web/login/pbkdf2"
)

// The general login (package S-01h, brief docs/briefs/S-01h.md section 5).

type gbed struct {
	t         *testing.T
	clk       *fake.FakeClock
	dir       string
	root, own string
	g         *General
	rnd       func([]byte) error
}

func newGBed(t *testing.T) *gbed {
	t.Helper()
	dir := t.TempDir()
	b := &gbed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), dir: dir,
		root: filepath.Join(dir, "etc-web-login"), own: filepath.Join(dir, "state-web-login"), rnd: (&seq{}).read}
	g, err := NewGeneral(GeneralConfig{Config: Config{Clock: b.clk, Path: b.root, Owner: self(), Random: func(p []byte) error { return b.rnd(p) }},
		OwnPath: b.own, OwnOwner: self()})
	if err != nil {
		t.Fatal(err)
	}
	g.SetIterations(minIterations)
	b.g = g
	return b
}

func (b *gbed) writeRoot(pw string) {
	b.t.Helper()
	h, err := NewHash([]byte(pw), minIterations, (&seq{n: 7}).read)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := WriteFile(b.root, h.Format(), self()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *gbed) writeOwn(pw string) {
	b.t.Helper()
	h, err := NewHash([]byte(pw), minIterations, (&seq{n: 9}).read)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := WriteOwn(b.own, h.Format()); err != nil {
		b.t.Fatal(err)
	}
}

var (
	lanPeer = netip.MustParseAddr("192.0.2.30")
	peerB   = netip.MustParseAddr("192.0.2.31")
)

// try is one login from peer after the spacing passed; allow is D5(a)'s verdict.
func (b *gbed) try(peer netip.Addr, pw string, allow bool) lite.LoginAnswer {
	b.clk.Advance(hashSpacing)
	return b.g.LoginFrom(peer, []byte(pw), allow)
}

func (b *gbed) session(pw string) string {
	b.t.Helper()
	a := b.try(lanPeer, pw, true)
	if a.Result != lite.LoginOK {
		b.t.Fatalf("login with %d bytes: %+v", len(pw), a)
	}
	return a.Token
}

func (b *gbed) change(token, current, next string) ChangeAnswer {
	b.clk.Advance(hashSpacing)
	return b.g.Change(lanPeer, token, []byte(current), []byte(next), true)
}

func TestDefaultWhenNoFiles(t *testing.T) {
	b := newGBed(t)
	if b.g.Source() != SourceDefault || !b.g.Ready() || b.g.FileReason() != "" {
		t.Fatalf("source %s", b.g.Source())
	}
	tok := b.session(DefaultPassword)
	if !b.g.MustChange(tok) || !b.g.Check(tok) {
		t.Fatal("a default session is not must-change")
	}
	if a := b.try(lanPeer, "wrong", true); a.Result != lite.LoginFailed {
		t.Fatalf("a wrong default: %+v", a)
	}
}

func TestNoLoginFileIsDefault(t *testing.T) {
	b := newGBed(t)
	if a := b.g.Login(lanPeer, []byte(DefaultPassword)); a.Result != lite.LoginFailed {
		t.Fatalf("lite.Auth's Login took the default without D5: %+v", a)
	}
	b.session(DefaultPassword)
}

func TestNoDefaultWhenRootFile(t *testing.T) {
	b := newGBed(t)
	b.writeRoot(testPassword)
	if a := b.try(lanPeer, DefaultPassword, true); a.Result != lite.LoginFailed {
		t.Fatalf("admin with root's file: %+v", a)
	}
	if tok := b.session(testPassword); b.g.MustChange(tok) || b.g.Source() != SourceRoot {
		t.Fatal("root's password session is must-change")
	}
}

func TestNoDefaultWhenOwnFile(t *testing.T) {
	b := newGBed(t)
	b.writeOwn(testPassword)
	if a := b.try(lanPeer, DefaultPassword, true); a.Result != lite.LoginFailed {
		t.Fatalf("admin with the own file: %+v", a)
	}
	if tok := b.session(testPassword); b.g.MustChange(tok) || b.g.Source() != SourceOwn {
		t.Fatal("own password session is must-change")
	}
}

// spoil makes a file invalid in one of the ways ReadFile refuses.
func spoil(t *testing.T, path, how string) {
	t.Helper()
	switch how {
	case "mode":
		_ = os.Chmod(path, 0o644) // #nosec G302 -- the refused mode under test
	case "size":
		_ = os.WriteFile(path, bytes.Repeat([]byte("a"), MaxFileSize+1), 0o600)
	case "format":
		_ = os.WriteFile(path, []byte("pbkdf2-sha256$1$x$y\n"), 0o600)
	case "symlink":
		_ = os.Remove(path)
		_ = os.Symlink(filepath.Join(filepath.Dir(path), "elsewhere"), path)
	}
}

func invalidNoLogin(t *testing.T, which string) {
	for _, how := range []string{"owner", "mode", "size", "format", "symlink"} {
		t.Run(how, func(t *testing.T) { invalidOne(t, which, how) })
	}
}

// invalidOne writes the file of which, makes it invalid by how, and expects no login at all.
func invalidOne(t *testing.T, which, how string) {
	b := newGBed(t)
	path, owner := b.root, &b.g.root
	if which == "own" {
		path, owner = b.own, &b.g.own
		b.writeOwn(testPassword)
	} else {
		b.writeRoot(testPassword)
	}
	if how == "owner" {
		owner.UID++
	} else {
		spoil(t, path, how)
	}
	if b.g.Ready() || b.g.FileReason() == "" || b.g.Source() != SourceRefused {
		t.Fatalf("an invalid %s file is taken", which)
	}
	for _, pw := range []string{DefaultPassword, testPassword} {
		if a := b.try(lanPeer, pw, true); a.Result != lite.LoginNoLogin {
			t.Fatalf("login with an invalid %s file: %+v", which, a)
		}
	}
}

func TestInvalidRootFileNoLogin(t *testing.T) { invalidNoLogin(t, "root") }
func TestInvalidOwnFileNoLogin(t *testing.T)  { invalidNoLogin(t, "own") }

func TestRootBeatsOwn(t *testing.T) {
	b := newGBed(t)
	b.writeOwn("own password 123")
	b.writeRoot(testPassword)
	if a := b.try(lanPeer, "own password 123", true); a.Result != lite.LoginFailed {
		t.Fatalf("the own password while root's file exists: %+v", a)
	}
	b.session(testPassword)
}

func TestSourceChangeEndsSessions(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	b.writeRoot(testPassword)
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("a default session outlived root's new file")
	}
	tok = b.session(testPassword)
	if err := os.Remove(b.root); err != nil {
		t.Fatal(err)
	}
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("a root session outlived the removal of root's file")
	}
}

func TestDefaultHashConstant(t *testing.T) {
	if got := base64.RawStdEncoding.EncodeToString([]byte(defaultSalt)); !bytes.Contains([]byte(defaultLine), []byte("$"+got+"$")) || len(defaultSalt) != saltLen {
		t.Fatalf("salt %q in %q", got, defaultLine)
	}
	key := pbkdf2.Key([]byte(DefaultPassword), []byte(defaultSalt), Iterations, keyLen)
	h := defaultHash()
	if h.Iter != Iterations || !bytes.Equal(h.Key, key) || !h.Verify([]byte("admin")) || h.Verify([]byte("Admin")) {
		t.Fatal("the built-in hash is not PBKDF2 of admin")
	}
}

func TestAdminRefusedAsNewPassword(t *testing.T) {
	if CheckNew([]byte("admin"), []byte("admin"), nil) != NewWeak {
		t.Fatal("admin accepted as a new password")
	}
	if CheckNew([]byte("x"), []byte("NetworkMeasureBox123"), []string{"NetworkMeasureBox123"}) != NewWeak {
		t.Fatal("a weak value accepted")
	}
	cases := map[string]string{"short": NewLength, string(bytes.Repeat([]byte("a"), 129)): NewLength,
		"tab\tinside password": NewControl, "the current one": NewSame, "a good new password": ""}
	for next, want := range cases {
		if got := CheckNew([]byte("the current one"), []byte(next), nil); got != want {
			t.Errorf("%q: %q, want %q", next, got, want)
		}
	}
	if _, err := NewHash([]byte("admin"), Iterations, (&seq{}).read); err == nil {
		t.Fatal("NewHash took admin")
	}
}

func TestShortPasswordNotHashedOutsideDefault(t *testing.T) {
	b := newGBed(t)
	b.writeOwn(testPassword)
	before := b.g.Hashes()
	if a := b.try(lanPeer, "admin", true); a.Result != lite.LoginFailed || b.g.Hashes() != before {
		t.Fatalf("a 5-byte password was hashed against a file: %+v, %d hashes", a, b.g.Hashes()-before)
	}
}

func TestDefaultTimingOneHash(t *testing.T) {
	b := newGBed(t)
	for _, pw := range []string{"a", "admin", "admi", string(bytes.Repeat([]byte("x"), MaxPassword))} {
		for _, allow := range []bool{true, false} {
			before := b.g.Hashes()
			b.try(peerB, pw, allow)
			if n := b.g.Hashes() - before; n != 1 {
				t.Fatalf("%d bytes, allow %v: %d hashes, want 1", len(pw), allow, n)
			}
			b.clk.Advance(maxWait)
		}
	}
}

// D5(a) refused: the default from a peer that does not meet it is a wrong password, counted.
func TestDefaultRefusedCounts(t *testing.T) {
	b := newGBed(t)
	if a := b.try(lanPeer, DefaultPassword, false); a.Result != lite.LoginFailed || b.g.Stats().Failed != 1 {
		t.Fatalf("%+v, %d failures", a, b.g.Stats().Failed)
	}
}

func TestGeneralReadyInDefault(t *testing.T) {
	b := newGBed(t)
	check := func(what string, ready bool) {
		t.Helper()
		if b.g.Ready() != ready || (b.g.FileReason() == "") != ready {
			t.Fatalf("%s: ready %v reason %q", what, b.g.Ready(), b.g.FileReason())
		}
	}
	check("default", true)
	b.writeOwn(testPassword)
	check("own", true)
	b.writeRoot(testPassword)
	check("root", true)
	spoil(t, b.root, "format")
	check("refused", false)
}

func TestCredentialsWritesOwnFile(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	a := b.change(tok, DefaultPassword, "a brand new password")
	if a.Result != ChangeOK {
		t.Fatalf("change: %+v", a)
	}
	st, err := os.Lstat(b.own)
	if err != nil || st.Mode().Perm() != 0o600 || !st.Mode().IsRegular() {
		t.Fatalf("own file: %v %v", st, err)
	}
	raw, _ := os.ReadFile(b.own)
	if bytes.Count(raw, []byte("\n")) != 1 || bytes.Contains(raw, []byte("brand new")) {
		t.Fatalf("own file content %q", raw)
	}
	if _, err := os.Lstat(b.own + ".new"); !os.IsNotExist(err) {
		t.Fatal("the temporary file is left")
	}
	if _, _, err := ReadFile(b.own, self()); err != nil {
		t.Fatalf("own file refused by ReadFile: %v", err)
	}
}

func TestWriteOwnStaleTmpLink(t *testing.T) {
	b := newGBed(t)
	target := filepath.Join(b.dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, b.own+".new"); err != nil {
		t.Fatal(err)
	}
	if err := WriteOwn(b.own, []byte("line\n")); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "keep" { // #nosec G304 -- the test's own temporary file
		t.Fatal("the link was followed")
	}
}

func TestCredentialsWriteFailKeepsDefault(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	other := b.session(DefaultPassword)
	if err := os.Chmod(b.dir, 0o500); err != nil { // #nosec G302 -- a read-only folder under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(b.dir, 0o700) }) // #nosec G302 -- restored for the cleanup
	if a := b.change(tok, DefaultPassword, "a brand new password"); a.Result != ChangeUnavailable {
		t.Fatalf("change into a read-only folder: %+v", a)
	}
	if b.g.Source() != SourceDefault || !b.g.Check(tok) || !b.g.Check(other) {
		t.Fatal("a failed write changed the state or ended sessions")
	}
}

func TestChangeEndsAllOtherSessions(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	others := []string{b.session(DefaultPassword), b.session(DefaultPassword)}
	a := b.change(tok, DefaultPassword, "a brand new password")
	if a.Result != ChangeOK {
		t.Fatalf("%+v", a)
	}
	for _, o := range append(others, tok) {
		if b.g.Check(o) {
			t.Fatal("a session of before the change lives on")
		}
	}
	if !b.g.Check(a.Token) || b.g.MustChange(a.Token) {
		t.Fatal("the new session is not live or still must-change")
	}
}

// D11: the digest recorded with the change keeps the caller's new session past two rechecks.
func TestChangeRotatesCallerSession(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	a := b.change(tok, DefaultPassword, "a brand new password")
	if a.Result != ChangeOK || a.Token == tok {
		t.Fatalf("%+v", a)
	}
	for range 2 {
		b.clk.Advance(recheckEvery + time.Second)
		if !b.g.Check(a.Token) {
			t.Fatal("the rotated session ended at a recheck")
		}
	}
	if b.g.Check(tok) {
		t.Fatal("the old token still works")
	}
	if b.session("a brand new password") == "" || b.try(lanPeer, DefaultPassword, true).Result != lite.LoginFailed {
		t.Fatal("the new password is not the one")
	}
}

func TestConcurrentChangeOneWins(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	gate, entered := make(chan struct{}), make(chan struct{})
	var once sync.Once
	b.rnd = func(p []byte) error { // the first change's salt waits here, inside the change
		once.Do(func() { close(entered); <-gate })
		return (&seq{n: 3}).read(p)
	}
	b.clk.Advance(hashSpacing)
	done := make(chan ChangeAnswer)
	go func() {
		done <- b.g.Change(lanPeer, tok, []byte(DefaultPassword), []byte("a brand new password"), true)
	}()
	<-entered
	hashes, failed := b.g.Hashes(), b.g.Stats().Failed
	b.clk.Advance(hashSpacing)
	loser := b.g.Change(lanPeer, tok, []byte(DefaultPassword), []byte("another new password"), true)
	if loser.Result != ChangeBusy || loser.Retry <= 0 || b.g.Hashes() != hashes || b.g.Stats().Failed != failed {
		t.Fatalf("loser %+v, %d hashes, %d failures", loser, b.g.Hashes()-hashes, b.g.Stats().Failed-failed)
	}
	close(gate)
	if a := <-done; a.Result != ChangeOK {
		t.Fatalf("winner %+v", a)
	}
}

func TestChangeWrongCurrentCounts(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	if a := b.change(tok, "not admin", "a brand new password"); a.Result != ChangeBadCurrent || b.g.Stats().Failed != 1 {
		t.Fatalf("%+v, %d failures", a, b.g.Stats().Failed)
	}
	if a := b.change("00", DefaultPassword, "a brand new password"); a.Result != ChangeNoSession {
		t.Fatalf("no session: %+v", a)
	}
}

func TestChangeManagedByRoot(t *testing.T) {
	b := newGBed(t)
	b.writeRoot(testPassword)
	tok := b.session(testPassword)
	if a := b.change(tok, testPassword, "a brand new password"); a.Result != ChangeManaged {
		t.Fatalf("%+v", a)
	}
	if _, err := os.Lstat(b.own); !os.IsNotExist(err) {
		t.Fatal("an own file was written while root's file decides")
	}
}

func TestRootCommandsClearOwnFile(t *testing.T) {
	b := newGBed(t)
	b.writeOwn("own password 123")
	d := ClientDeps{In: bytes.NewReader([]byte(testPassword + "\n")), Path: b.root, Owner: self(), Random: (&seq{}).read, Iter: minIterations}
	if r := SetRoot(d, b.own); r != "" {
		t.Fatal(r)
	}
	if _, err := os.Lstat(b.own); !os.IsNotExist(err) || b.g.Source() != SourceRoot {
		t.Fatal("--web-password left the own file")
	}
	b.writeOwn("own password 123")
	if r := ClearAll(d, b.own); r != "" {
		t.Fatal(r)
	}
	if b.g.Source() != SourceDefault {
		t.Fatalf("after clear: %s", b.g.Source())
	}
}

// Review M1: live sessions end when a login file becomes invalid.
func TestInvalidFileEndsSessions(t *testing.T) {
	b := newGBed(t)
	b.writeOwn(testPassword)
	tok := b.session(testPassword)
	spoil(t, b.own, "format")
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("a session outlived its login file becoming invalid")
	}
	b.writeOwn(testPassword)
	b.clk.Advance(recheckEvery)
	if b.g.Check(tok) {
		t.Fatal("the session came back with a valid file")
	}
}

// Review M2: the temporary file is created exclusively and without following a link: a link or
// a file planted after the stale one was removed makes the write fail, the link's target kept.
func TestWriteOwnExclusiveNoFollow(t *testing.T) {
	b := newGBed(t)
	target := filepath.Join(b.dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	plants := map[string]func(tmp string){
		"symlink": func(tmp string) { _ = os.Symlink(target, tmp) },
		"file":    func(tmp string) { _ = os.WriteFile(tmp, []byte("planted"), 0o600) },
	}
	for name, plant := range plants {
		if err := writeOwn(b.own, []byte("line\n"), plant); err == nil {
			t.Fatalf("%s planted at the temporary path: the write went on", name)
		}
		if raw, _ := os.ReadFile(target); string(raw) != "keep" { // #nosec G304 -- the test's own temporary file
			t.Fatalf("%s: the target was written", name)
		}
		if _, err := os.Lstat(b.own); !os.IsNotExist(err) {
			t.Fatalf("%s: the login file was made", name)
		}
		_ = os.Remove(b.own + ".new")
	}
}

// Review M4: from a peer that does not meet D5(a) the factory password is a wrong current one.
func TestChangeDefaultNeedsAllowedPeer(t *testing.T) {
	b := newGBed(t)
	tok := b.session(DefaultPassword)
	b.clk.Advance(hashSpacing)
	a := b.g.Change(peerA, tok, []byte(DefaultPassword), []byte("a brand new password"), false)
	if a.Result != ChangeBadCurrent || b.g.Source() != SourceDefault || b.g.Stats().Failed != 1 {
		t.Fatalf("%+v, source %s, %d failures", a, b.g.Source(), b.g.Stats().Failed)
	}
}

// Review M7: --web-password-clear removes the own file first; when root's file cannot be removed
// root's file still decides (the own password is not promoted).
func TestClearAllOwnFirst(t *testing.T) {
	b := newGBed(t)
	rootDir := filepath.Join(b.dir, "etc")
	if err := os.Mkdir(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.root = filepath.Join(rootDir, "web-login")
	b.g.rootPath = b.root
	b.writeRoot(testPassword)
	b.writeOwn("own password 123")
	if err := os.Chmod(rootDir, 0o500); err != nil { // #nosec G302 -- root's file cannot be removed
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rootDir, 0o700) }) // #nosec G302 -- restored
	d := ClientDeps{Path: b.root, Owner: self()}
	if r := ClearAll(d, b.own); r == "" {
		t.Fatal("clear reported success")
	}
	if _, err := os.Lstat(b.own); !os.IsNotExist(err) || b.g.Source() != SourceRoot {
		t.Fatalf("after a failed clear: own file %v, source %s", err, b.g.Source())
	}
}
