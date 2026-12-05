package login

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func clientDeps(t *testing.T, in string) ClientDeps {
	t.Helper()
	return ClientDeps{In: strings.NewReader(in), Path: filepath.Join(t.TempDir(), "web-login"), Owner: self(), Random: (&seq{}).read, Iter: minIterations}
}

// TestPasswordOnlyFromStdin (R1): the password is the one line of standard input; the file it
// writes verifies it, has mode 0640 and the given owner.
func TestPasswordOnlyFromStdin(t *testing.T) {
	d := clientDeps(t, testPassword+"\n")
	if r := Set(d); r != "" {
		t.Fatalf("set: %s", r)
	}
	h, raw, err := ReadFile(d.Path, d.Owner)
	if err != nil || !h.Verify([]byte(testPassword)) || strings.Contains(string(raw), testPassword) {
		t.Fatalf("file: %v", err)
	}
	if st, _ := os.Stat(d.Path); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", st.Mode())
	}
	if _, err := os.Stat(d.Path + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the temporary file was left")
	}
	// a second set replaces it; clear removes it
	d.In = strings.NewReader("another password")
	if r := Set(d); r != "" {
		t.Fatal(r)
	}
	if h, _, _ := ReadFile(d.Path, d.Owner); !h.Verify([]byte("another password")) {
		t.Fatal("not replaced")
	}
	if r := Clear(d); r != "" {
		t.Fatal(r)
	}
	if _, _, err := ReadFile(d.Path, d.Owner); ReasonOf(err) != ReasonMissing {
		t.Fatal("not removed")
	}
}

// TestClientRefusals (R1): not root, a terminal, a short, long, two-line or control-byte input.
func TestClientRefusals(t *testing.T) {
	for _, c := range []struct {
		in   string
		edit func(*ClientDeps)
		want string
	}{
		{testPassword, func(d *ClientDeps) { d.Owner.UID = otherUID() }, ClientNotRoot},
		{testPassword, func(d *ClientDeps) { d.Terminal = true }, ClientTerminal},
		{"", nil, ClientLength},
		{"short\n", nil, ClientLength},
		{strings.Repeat("a", MaxPassword+1) + "\n", nil, ClientLength},
		{strings.Repeat("a", 400), nil, ClientLength},
		{testPassword + "\nsecond line\n", nil, ClientLength},
		{"with\x00nul byte!", nil, ClientBadByte},
		{"with\rcarriage return", nil, ClientBadByte},
		{testPassword, func(d *ClientDeps) { d.Random = func([]byte) error { return errors.New("no") } }, ClientHashFailed},
		{testPassword, func(d *ClientDeps) { d.Path = filepath.Join(d.Path, "x", "y") }, ClientWriteFailed},
	} {
		d := clientDeps(t, c.in)
		if c.edit != nil {
			c.edit(&d)
		}
		if c.want == ClientNotRoot && !chownRefused(t) {
			continue // root (also in a user namespace) may give the file away; see chownRefused
		}
		if got := Set(d); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
	if pw, r := ReadPassword(strings.NewReader(strings.Repeat("b", MaxPassword) + "\n")); r != "" || len(pw) != MaxPassword {
		t.Errorf("the longest password: %q", r)
	}
}

// TestStaleTemporaryLinkNotFollowed (D3): a link left at web-login.new is removed, never written
// through.
func TestStaleTemporaryLinkNotFollowed(t *testing.T) {
	d := clientDeps(t, testPassword)
	target := filepath.Join(t.TempDir(), "elsewhere")
	_ = os.WriteFile(target, []byte("keep"), 0o600)
	_ = os.Symlink(target, d.Path+".new")
	if r := Set(d); r != "" {
		t.Fatal(r)
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" { // #nosec G304 -- the test's own file in t.TempDir
		t.Fatal("written through a link")
	}
}

// otherUID is a user the test is not: chown to it is refused unless the test runs as root.
func otherUID() int { return os.Getuid() + 1 }

// chownRefused tells whether this process gets EPERM when it gives a file to otherUID, the
// refusal the not_root case needs. Root may give it away; in a user namespace that maps only
// the caller's own user (the gate's offline namespace, tools/lib.sh nmb_offline) the kernel
// answers EINVAL for the unmapped user instead, so the case cannot be shown there.
func chownRefused(t *testing.T) bool {
	t.Helper()
	p := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := os.Chown(p, otherUID(), os.Getgid())
	if !errors.Is(err, syscall.EPERM) {
		t.Logf("chown to uid %d: %v; the not_root case is not shown here", otherUID(), err)
		return false
	}
	return true
}
