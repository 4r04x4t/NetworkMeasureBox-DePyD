//go:build !router

package general

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
)

// BOT-LIVE: systemd 259 and 262 hand the credential over as root:root 0440 (the service's user
// reads it through an ACL); the bot took only 0400 and so never started. Group read is taken in
// that form only; group read of another owner or group, and group write, stay refused.
func TestCredentialSystemdForm(t *testing.T) {
	for _, c := range []struct {
		mode, uid, gid uint32
		ok             bool
	}{{0o440, 0, 0, true}, {0o400, 373, 373, true}, {0o440, 373, 0, false}, {0o440, 0, 373, false}, {0o440, 373, 373, false}} {
		if got := credGroupOK(c.mode, c.uid, c.gid) == ""; got != c.ok {
			t.Errorf("%o %d:%d: %v", c.mode, c.uid, c.gid, got)
		}
	}
	if groupOthersAll&^credGroupRead != 0o037 {
		t.Fatal("more than group read let through")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the fixture's mode
		t.Fatal(err)
	}
	writeCredential(t, filepath.Join(dir, CredentialName), bottest.SecretFile("chat_ids = 4242"), 0o440)
	if _, why := ReadCredential(dir, uint32(os.Getuid())); os.Getgid() != 0 && why != secret.ReasonMode { // #nosec G115 -- a uid fits
		t.Errorf("0440 in a user's group: %q", why)
	}
}
