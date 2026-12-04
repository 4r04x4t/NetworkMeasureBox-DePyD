//go:build !router

package botact

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/bot/secret"
)

// harnessOwner stands for nmbd in the harness: a user that is not root.
const harnessOwner = 65534

// BOT-WEB: under nmb-botact.service's sandbox (tools/unit-harness.sh) the helper is root with
// exactly the two DAC capabilities; it can read and delete a token file that only another user
// can read, publish its files, reach the network's address families and no other.
func TestHarnessUnit(t *testing.T) {
	if os.Getenv("NMB_UNIT_HARNESS") == "" {
		t.Skip("only under tools/unit-harness.sh")
	}
	st, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(st), "\n") {
		if strings.HasPrefix(l, "CapEff:") && strings.TrimSpace(strings.TrimPrefix(l, "CapEff:")) != "0000000000000006" {
			t.Fatalf("capabilities: %s (want CAP_DAC_OVERRIDE and CAP_DAC_READ_SEARCH only)", l)
		}
	}
	if fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0); err != nil {
		t.Fatalf("AF_INET refused: %v (--pair needs Telegram)", err)
	} else {
		_ = syscall.Close(fd)
	}
	if fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, 0); err == nil {
		_ = syscall.Close(fd)
		t.Fatal("an AF_PACKET socket must be refused")
	}
	if err := os.WriteFile("/usr/nmb-botact-harness", nil, 0o600); err == nil {
		_ = os.Remove("/usr/nmb-botact-harness")
		t.Fatal("/usr is writable")
	}
	dir := filepath.Join(t.TempDir(), "botact")
	tok := filepath.Join(dir, TokenName)
	if err := os.Mkdir(dir, 0o700); err != nil || os.WriteFile(tok, []byte("123:abc\n"), 0o600) != nil ||
		os.Chown(tok, harnessOwner, harnessOwner) != nil || os.Chown(dir, harnessOwner, harnessOwner) != nil {
		t.Skip("cannot hand the folder to another user here")
	}
	b, why := secret.ReadBytes(tok, secret.Owner{UID: harnessOwner}, TokenMax, 0o077)
	if why != "" || strings.TrimSpace(string(b)) != "123:abc" {
		t.Fatalf("token file: %q %q", b, why)
	}
	Machine{Dir: dir}.DropToken()
	if _, err := os.Lstat(tok); !os.IsNotExist(err) {
		t.Fatalf("the token file outlived the helper: %v", err)
	}
	fs := FileStore{Dir: t.TempDir()}
	if fs.Save(Result{ID: "0123456789abcdef", Action: ActStatus, Outcome: OutOK}) != nil || fs.SaveStatus(Status{Done: 1}) != nil {
		t.Fatal("the helper cannot publish")
	}
}
