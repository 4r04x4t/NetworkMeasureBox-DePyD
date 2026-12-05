//go:build !router

package botact

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/bot/secret"
	"nmb/internal/testbed/tier"
)

// BOT-WEB: under nmb-botact.service's sandbox (tools/unit-harness.sh) the helper is root with
// exactly the two DAC capabilities; it can read and delete a token file no mode bit lets it
// reach, publish its files, reach the network's address families and no other.
func TestHarnessUnit(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_UNIT_HARNESS") // tools/unit-harness.sh
	st, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(st), "\n") {
		if strings.HasPrefix(l, "CapEff:") && strings.TrimSpace(strings.TrimPrefix(l, "CapEff:")) != "0000000000000006" {
			t.Fatalf("capabilities: %s (want CAP_DAC_OVERRIDE and CAP_DAC_READ_SEARCH only)", l)
		}
	}
	harnessSandboxLimits(t)
	// Mode 0000 on the folder and the file: even root reads and deletes them only with the two
	// DAC capabilities, as it must for nmbd's 0700 folder and 0600 token file.
	dir := filepath.Join(t.TempDir(), "botact")
	tok := filepath.Join(dir, TokenName)
	if err := os.Mkdir(dir, 0o700); err != nil || os.WriteFile(tok, []byte("123:abc\n"), 0o600) != nil ||
		os.Chmod(tok, 0) != nil || os.Chmod(dir, 0) != nil {
		t.Fatal("setup")
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()                                              // #nosec G302 -- the mode the code under test expects of a fixture
	b, why := secret.ReadBytes(tok, secret.Owner{UID: uint32(os.Getuid())}, TokenMax, 0o077) // #nosec G115 -- a uid is never negative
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

// harnessSandboxLimits: AF_INET is open (--pair needs Telegram), AF_PACKET is refused and /usr is
// read-only.
func harnessSandboxLimits(t *testing.T) {
	t.Helper()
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
}
