//go:build !router

package components

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// INSTFIX2 (Debian 13 VPS, 2026-12-06): install.sh puts in place every base service the README's
// manual steps name: the root helpers, nmb-netd and the Ookla runner, with the same paths, modes
// and units; a rerun changes nothing more; the way back removes them again.

var baseBins = []string{"nmb-sysact-apply", "nmb-botact-apply", "nmb-maint-apply", "nmb-update-apply", "nmb-netd", "nmb-ookla"}

// baseFiles is each installed path with its mode, as packaging/README.md's manual steps give it.
var baseFiles = map[string]os.FileMode{
	"usr/lib/nmbd/nmb-sysact-apply": 0o755, "usr/lib/nmbd/nmb-botact-apply": 0o755,
	"usr/lib/nmbd/nmb-maint-apply": 0o755, "usr/lib/nmbd/nmb-update-apply": 0o755,
	"usr/bin/nmb-netd": 0o755, "usr/bin/nmb-ookla": 0o755,
	"usr/lib/sysusers.d/nmb-netd.conf": 0o644, "usr/lib/sysusers.d/nmb-ookla.conf": 0o644,
	"etc/tmpfiles.d/nmb-helpers.conf": 0o644,
	"var/lib/nmbd/sysact":             0o700, "var/lib/nmbd/botact": 0o700, "var/lib/nmbd/maint": 0o700, "var/lib/nmbd/update": 0o700,
	"var/lib/nmb-ookla": 0o755, "var/lib/nmb-ookla/1.2.0": 0o755,
}

var baseUnits = []string{"nmb-sysact.path", "nmb-sysact.service", "nmb-botact.path", "nmb-botact.service",
	"nmb-maint.path", "nmb-maint.service", "nmb-maint.timer", "nmb-crashscan.service", "nmb-crashscan.timer",
	"nmb-update.path", "nmb-update.service", "nmb-netd.service",
	"nmb-ookla.service", "nmb-ookla-install.service", "nmb-ookla-withdraw.service"}

const baseEnable = "nmb-sysact.path nmb-botact.path nmb-maint.path nmb-maint.timer nmb-crashscan.timer nmb-update.path nmb-netd.service"

func TestInstallerBaseServices(t *testing.T) {
	r := newKitTree(t, "ID=debian\nVERSION_ID=\"13\"\n", append(allBins, baseBins...)...)
	r.install(t, "--recommended", "--no-start")
	if r.code != 0 {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
	r.checkBase(t)
	stubLog, _ := os.ReadFile(r.log)
	log := string(stubLog)
	for _, want := range []string{
		"systemctl enable nmbd.service nmb-components.path " + baseEnable,
		"systemd-sysusers --root " + r.root + " " + r.root + "/usr/lib/sysusers.d/nmb-netd.conf",
		"systemd-sysusers --root " + r.root + " " + r.root + "/usr/lib/sysusers.d/nmb-ookla.conf",
		"systemd-tmpfiles --root " + r.root + " --create /etc/tmpfiles.d/nmb-helpers.conf",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in:\n%s", want, log)
		}
	}
	if strings.Contains(log, "enable nmb-ookla") || strings.Contains(log, " nmb-ookla.service\n") {
		t.Error("Ookla enabled before its terms were accepted")
	}

	// A rerun is idempotent: the same files, no failure, the record kept.
	before := r.snapshot(t)
	r.install(t, "--recommended", "--no-start")
	if r.code != 0 || !strings.Contains(r.out, "earlier install found") {
		t.Fatalf("rerun exit %d:\n%s", r.code, r.out)
	}
	if after := r.snapshot(t); after != before {
		t.Errorf("rerun changed the tree:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	r.checkBase(t)

	r.run(t, "uninstall.sh", "--root", r.root)
	if r.code != 0 || !strings.Contains(r.out, "equals the pre-install record") {
		t.Fatalf("way back: exit %d:\n%s", r.code, r.out)
	}
	for p := range baseFiles {
		if _, err := os.Lstat(filepath.Join(r.root, p)); err == nil && !strings.HasPrefix(p, "var/lib/nmbd/") {
			t.Errorf("%s stayed after the way back", p)
		}
	}
}

func (r *kitRun) checkBase(t *testing.T) {
	t.Helper()
	for p, mode := range baseFiles {
		fi, err := os.Lstat(filepath.Join(r.root, p))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want mode %o", p, fi, err, mode)
		}
	}
	for _, u := range baseUnits {
		b, err := os.ReadFile(filepath.Join(r.root, "etc/systemd/system", u)) // #nosec G304 -- the test's temp tree
		if err != nil {
			t.Errorf("unit %s: %v", u, err)
			continue
		}
		src, _ := os.ReadFile(filepath.Join("../../packaging/systemd", u)) // #nosec G304 -- a repository file
		if string(b) != string(src) {
			t.Errorf("unit %s differs from the kit's", u)
		}
	}
}

// snapshot lists every path of the tree with its mode and size (the backup folder aside).
func (r *kitRun) snapshot(t *testing.T) string {
	t.Helper()
	var sb strings.Builder
	err := filepath.Walk(r.root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(r.root, p)
		if strings.HasPrefix(rel, "var/backups") {
			return nil
		}
		sb.WriteString(rel + " " + fi.Mode().String() + " ")
		if !fi.IsDir() {
			sb.WriteString(strconv.FormatInt(fi.Size(), 10))
		}
		sb.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// A binary missing from --bin-dir skips its row with a warning; nmbd still installs.
func TestInstallerBaseMissingBinary(t *testing.T) {
	r := newKitTree(t, ubuntu, allBins...)
	r.install(t, "--none", "--no-start")
	if r.code != 0 || !strings.Contains(r.out, "not installed: sysact botact maint update netd ookla") {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
	if _, err := os.Stat(filepath.Join(r.root, "etc/systemd/system/nmb-netd.service")); err == nil {
		t.Error("a unit was placed without its binary")
	}
}

// Security: a link at a helper's request folder is refused before any change.
func TestInstallerBaseRefusesLinkedFolder(t *testing.T) {
	r := newKitTree(t, ubuntu, append(allBins, baseBins...)...)
	if err := os.MkdirAll(filepath.Join(r.root, "var/lib/nmbd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(r.root, "var/lib/nmbd/sysact")); err != nil {
		t.Fatal(err)
	}
	r.install(t, "--none", "--no-start")
	if r.code != 1 || !strings.Contains(r.out, "check FAIL: folder /var/lib/nmbd/sysact") {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
}

// The bot without /etc/nmb/bot-secret is installed, not enabled, and the run says it needs its
// token, not that it failed.
func TestInstallerBotNeedsToken(t *testing.T) {
	r := newKitTree(t, ubuntu, append(allBins, baseBins...)...)
	r.install(t, "--components", "bot", "--dry-run")
	if r.code != 0 || !strings.Contains(r.out, "part bot: installed; it starts once its token is set") ||
		strings.Contains(r.out, "apply enable bot") || strings.Contains(r.out, "failed") {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
	writeT(t, filepath.Join(r.root, "etc/nmb/bot-secret"), "x", 0o600)
	r.install(t, "--components", "bot", "--dry-run")
	if !strings.Contains(r.out, "nmb-components-apply enable bot") {
		t.Fatalf("bot with its secret not enabled:\n%s", r.out)
	}
}
