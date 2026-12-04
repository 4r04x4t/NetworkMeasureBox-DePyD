package fulld

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/tailscale"
)

const fakeKey = "tskey-auth-kFAKE1234CNTRL-0123456789abcdef"

// TestTailscaleKeyLogin (TS-INSTALL): the key goes once to the login, the file is removed after a
// login and after a refusal, kept only while tailscaled is not running; no output holds the key.
func TestTailscaleKeyLogin(t *testing.T) {
	for _, c := range []struct {
		name    string
		content string
		link    bool
		err     error
		code    int
		kept    bool
		calls   int
	}{
		{"ok", fakeKey + "\n", false, nil, 0, false, 1},
		{"refused", fakeKey, false, errors.New("invalid key: " + fakeKey), 1, false, 1},
		{"not running", fakeKey, false, tailscale.ErrNotRunning, 2, true, 1},
		{"not a key", "hello world, no key here", false, nil, 1, false, 0},
		{"too big", strings.Repeat("a", 300), false, nil, 1, false, 0},
		{"link", fakeKey, true, nil, 1, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			f := filepath.Join(dir, "tailscale-authkey")
			src := f
			if c.link {
				src = filepath.Join(dir, "real")
			}
			if err := os.WriteFile(src, []byte(c.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.link {
				if err := os.Symlink(src, f); err != nil {
					t.Fatal(err)
				}
			}
			var got []string
			login := func(_ context.Context, k string) error { got = append(got, k); return c.err }
			var out, errb bytes.Buffer
			code := tsKeyLogin([]string{filepath.Join(dir, "none"), f}, login, &out, &errb)
			if code != c.code || len(got) != c.calls {
				t.Fatalf("code %d calls %d; out %q err %q", code, len(got), out.String(), errb.String())
			}
			if c.calls == 1 && got[0] != fakeKey {
				t.Fatalf("key %q", got[0])
			}
			if _, err := os.Lstat(f); (err == nil) != c.kept {
				t.Fatalf("file kept %v, want %v", err == nil, c.kept)
			}
			if c.link {
				if b, err := os.ReadFile(src); err != nil || string(b) != fakeKey {
					t.Fatal("the link's target was touched")
				}
			}
			if strings.Contains(out.String()+errb.String(), "kFAKE") {
				t.Fatalf("output holds the key: %q %q", out.String(), errb.String())
			}
		})
	}
	var out bytes.Buffer
	if tsKeyLogin([]string{filepath.Join(t.TempDir(), "none")}, nil, &out, &out) != 0 || !strings.Contains(out.String(), "no key file") {
		t.Fatal(out.String())
	}
}
