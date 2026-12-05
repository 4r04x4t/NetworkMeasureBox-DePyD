//go:build !router

package maint

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"nmb/internal/testbed/tier"
)

// TestHarnessUnderHelperSandbox is run as root by systemd-run with nmb-maint.service's sandbox
// (NMB_MAINT_HARNESS=1; see the CHANGELOG's HEAL entry): tier 2 writes a settings file into a
// folder owned by another user, owned as that folder (CAP_CHOWN, CAP_DAC_OVERRIDE of the
// unit's bounding set), and tier 3 swaps a root-owned nmbd.previous back. Only folders of the
// unit's private /tmp are used. Skipped elsewhere.
func TestHarnessUnderHelperSandbox(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_MAINT_HARNESS")
	if os.Geteuid() != 0 {
		t.Fatal("the helper's sandbox harness runs as root")
	}
	base := t.TempDir()
	set := filepath.Join(base, "nmbd")
	if err := os.Mkdir(set, 0o700); err != nil {
		t.Fatal(err)
	}
	const nobody = 65534
	if err := os.Chown(set, nobody, nobody); err != nil {
		t.Fatal(err)
	}
	if err := restoreSettingIn(set, "box-settings.conf", []byte("a = 1\n")); err != nil {
		t.Fatalf("tier 2 under the sandbox: %v", err)
	}
	fi, err := os.Lstat(filepath.Join(set, "box-settings.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if st := fi.Sys().(*syscall.Stat_t); st.Uid != nobody || fi.Mode().Perm() != 0o600 {
		t.Fatalf("owner %d mode %v", st.Uid, fi.Mode())
	}
	harnessTier3(t, base)
}

// harnessTier3: a root-owned nmbd.previous is swapped back once; a second swap has none.
func harnessTier3(t *testing.T, base string) {
	t.Helper()
	bin := filepath.Join(base, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	for name, body := range map[string]string{binName: "crashing", prevName: "previous"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
			t.Fatal(err)
		}
	}
	if err := swapPrevious(bin); err != nil {
		t.Fatalf("tier 3 under the sandbox: %v", err)
	}
	now, _ := os.ReadFile(filepath.Join(bin, binName))     // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	kept, _ := os.ReadFile(filepath.Join(bin, failedName)) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if string(now) != "previous" || string(kept) != "crashing" {
		t.Fatalf("after the swap: %q %q", now, kept)
	}
	if err := swapPrevious(bin); err != ErrNoPrevious {
		t.Fatalf("second swap: %v", err)
	}
}
