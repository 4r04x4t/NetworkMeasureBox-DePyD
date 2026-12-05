//go:build !router

package fulld

import (
	"bytes"
	"context"
	"errors"
	tclock "nmb/internal/testbed/clock"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/tailscale"
)

const fakeKey = "tskey-auth-kFAKE1234CNTRL-0123456789abcdef"

// keyCase is one key file the login is given and what must follow.
type keyCase struct {
	name    string
	content string
	link    bool
	err     error
	code    int
	kept    bool
	calls   int
}

// TestTailscaleKeyLogin (TS-INSTALL): the key goes once to the login, the file is removed after a
// login and after a refusal, kept only while tailscaled is not running; no output holds the key.
func TestTailscaleKeyLogin(t *testing.T) {
	for _, c := range []keyCase{
		{"ok", fakeKey + "\n", false, nil, 0, false, 1},
		{"refused", fakeKey, false, errors.New("invalid key: " + fakeKey), 1, false, 1},
		{"not running", fakeKey, false, tailscale.ErrNotRunning, 2, true, 1},
		{"not a key", "hello world, no key here", false, nil, 1, false, 0},
		{"too big", strings.Repeat("a", 300), false, nil, 1, false, 0},
		{"link", fakeKey, true, nil, 1, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) { checkKeyLogin(t, c) })
	}
	var out bytes.Buffer
	if tsKeyLogin([]string{filepath.Join(t.TempDir(), "none")}, nil, tclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC), &out, &out) != 0 || !strings.Contains(out.String(), "no key file") {
		t.Fatal(out.String())
	}
}

func checkKeyLogin(t *testing.T, c keyCase) {
	dir := t.TempDir()
	f, src := writeKeyFile(t, dir, c)
	var got []string
	login := func(_ context.Context, k string) error { got = append(got, k); return c.err }
	var out, errb bytes.Buffer
	code := tsKeyLogin([]string{filepath.Join(dir, "none"), f}, login, tclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC), &out, &errb)
	if code != c.code || len(got) != c.calls {
		t.Fatalf("code %d calls %d; out %q err %q", code, len(got), out.String(), errb.String())
	}
	if c.calls == 1 && got[0] != fakeKey {
		t.Fatalf("key %q", got[0])
	}
	if _, err := os.Lstat(f); (err == nil) != c.kept {
		t.Fatalf("file kept %v, want %v", err == nil, c.kept)
	}
	if b, err := os.ReadFile(src); c.link && (err != nil || string(b) != fakeKey) { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Fatal("the link's target was touched")
	}
	if strings.Contains(out.String()+errb.String(), "kFAKE") {
		t.Fatalf("output holds the key: %q %q", out.String(), errb.String())
	}
}

// writeKeyFile writes the case's key file in dir (as a link to another file for c.link) and
// returns the key file's path and the written file's.
func writeKeyFile(t *testing.T, dir string, c keyCase) (f, src string) {
	t.Helper()
	f = filepath.Join(dir, "tailscale-authkey")
	src = f
	if c.link {
		src = filepath.Join(dir, "real")
	}
	if err := os.WriteFile(src, []byte(c.content), 0o600); err != nil {
		t.Fatal(err)
	}
	if !c.link {
		return f, src
	}
	if err := os.Symlink(src, f); err != nil {
		t.Fatal(err)
	}
	return f, src
}
