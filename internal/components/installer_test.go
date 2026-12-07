//go:build !router

package components

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The installer's tests (COMP slice 2): packaging/install/install.sh runs in a fake root tree
// (--root) with recording stubs for the system commands on PATH, so nothing of the host changes.

const installDir = "../../packaging/install"

// stubs are the system commands the kit calls; each records its arguments. The remote login
// service is active and port 22 listens, nothing else runs.
var stubs = map[string]string{
	"systemctl": `case "$*" in *"is-active --quiet ssh.service"*) exit 0 ;; *is-active* | *is-enabled*) exit 3 ;; esac
echo "systemctl $*" >>"$STUB_LOG"`,
	"ss":               `case "$*" in *":22"*) echo "LISTEN 0 128 0.0.0.0:22 0.0.0.0:*" ;; esac`,
	"systemd-sysusers": `echo "systemd-sysusers $*" >>"$STUB_LOG"`,
	"systemd-analyze":  `echo "systemd-analyze $*" >>"$STUB_LOG"`,
	"systemd-tmpfiles": `echo "systemd-tmpfiles $*" >>"$STUB_LOG"`,
	"sysctl":           `echo "sysctl $*" >>"$STUB_LOG"`,
	"userdel":          `echo "userdel $*" >>"$STUB_LOG"`,
	"groupdel":         `echo "groupdel $*" >>"$STUB_LOG"`,
}

type kitRun struct {
	root, bins, log string
	out             string
	code            int
}

// newKitTree makes the fake machine: os-release, account files, the kernel files the checks read,
// and a --bin-dir with the named binaries (fake bytes: the ELF check is off in a fake tree).
func newKitTree(t *testing.T, osRelease string, bins ...string) *kitRun {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	d := t.TempDir()
	r := &kitRun{root: filepath.Join(d, "root"), bins: filepath.Join(d, "bin"), log: filepath.Join(d, "stub.log")}
	files := map[string]string{ // #nosec G101 -- test data, no real credential
		"etc/os-release": osRelease, "etc/passwd": "root:x:0:0::/root:/bin/sh\n", "etc/group": "root:x:0:\n",
		"proc/sys/kernel/seccomp/actions_avail": "kill_process kill_thread trap errno log allow\n",
		"proc/sys/net/ipv4/ping_group_range":    "1\t0\n",
	}
	for name, body := range files {
		writeT(t, filepath.Join(r.root, name), body, 0o644)
	}
	if err := os.MkdirAll(filepath.Join(r.root, "etc/sysctl.d"), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	for _, b := range bins {
		writeT(t, filepath.Join(r.bins, b), "fake "+b, 0o755)
	}
	for name, body := range stubs {
		writeT(t, filepath.Join(d, "stub", name), "#!/bin/sh\n"+body+"\n", 0o755)
	}
	t.Setenv("PATH", filepath.Join(d, "stub")+":"+os.Getenv("PATH"))
	t.Setenv("STUB_LOG", r.log)
	return r
}

func writeT(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// run starts one kit script with stdin not a terminal.
func (r *kitRun) run(t *testing.T, script string, args ...string) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(installDir, script)}, args...)...) // #nosec G204 -- the test's own fixed command
	cmd.Stdin = bytes.NewReader(nil)
	out, err := cmd.CombinedOutput()
	r.out, r.code = string(out), 0
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
}

func (r *kitRun) install(t *testing.T, args ...string) {
	t.Helper()
	r.run(t, "install.sh", append([]string{"--bin-dir", r.bins, "--root", r.root}, args...)...)
}

const ubuntu = "ID=ubuntu\nVERSION_ID=\"26.04\"\n"

var allBins = []string{"nmbd", "nmb-components-apply", "nmb-bot", "nmb-iperf3", "nmb-adblock", "nmb-wg", "nmb-ovpn", "nmb-proxy", "nmb-cli"}

// The option parsing: one choice only, catalog ids only, no delegated part, no free text, and a
// headless run without a choice is refused before anything is checked or changed.
func TestInstallerChoiceOptions(t *testing.T) {
	cases := []struct {
		args   []string
		code   int
		chosen string // the "parts chosen:" line, or the refusal text
	}{
		{[]string{"--recommended", "--dry-run"}, 0, "parts chosen: iperf3-client iperf3-server bot cli"},
		{[]string{"--none", "--dry-run"}, 0, "parts chosen: none"},
		{[]string{"--components", "bot,proxy,bot", "--dry-run"}, 0, "parts chosen: bot proxy"},
		{[]string{"--components", "ookla", "--dry-run"}, 1, "unknown or delegated component 'ookla'"},
		{[]string{"--components", "nope", "--dry-run"}, 1, "unknown or delegated component 'nope'"},
		{[]string{"--components", "bot;id", "--dry-run"}, 1, "is not a catalog id"},
		{[]string{"--components", "../bot", "--dry-run"}, 1, "is not a catalog id"},
		{[]string{"--none", "--recommended", "--dry-run"}, 1, "give only one of"},
		{[]string{"--dry-run"}, 1, "no terminal: give --components a,b, --recommended or --none"},
		{[]string{"--bogus"}, 1, "unknown option --bogus"},
	}
	for _, c := range cases {
		r := newKitTree(t, ubuntu, allBins...)
		r.install(t, c.args...)
		if r.code != c.code || !strings.Contains(r.out, c.chosen) {
			t.Errorf("%v: exit %d, want %d with %q:\n%s", c.args, r.code, c.code, c.chosen, r.out)
		}
		if _, err := os.Stat(filepath.Join(r.root, "usr")); err == nil {
			t.Errorf("%v: a dry run or refusal wrote into the tree", c.args)
		}
	}
}

// A chosen part whose binary is not in --bin-dir is refused by the checks, before any change.
func TestInstallerRefusesMissingPartBinary(t *testing.T) {
	r := newKitTree(t, ubuntu, "nmbd", "nmb-components-apply")
	r.install(t, "--components", "bot")
	if r.code != 1 || !strings.Contains(r.out, "component bot:") || !strings.Contains(r.out, "nothing was changed") {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
}

// The kit layout the helper expects, the parts asked through the same helper as the web page,
// no password anywhere, and the way back to the pre-install record.
func TestInstallerKitLayoutAndWayBack(t *testing.T) {
	r := newKitTree(t, ubuntu, allBins...)
	r.install(t, "--components", "bot,iperf3-client", "--no-start")
	if r.code != 0 {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
	for _, p := range []string{"usr/bin/nmbd", "usr/lib/nmbd/nmb-components-apply", "usr/lib/nmbd/kit/bin/nmb-bot",
		"usr/lib/nmbd/kit/bin/nmb-proxy", "usr/lib/nmbd/kit/units/nmb-bot.service", "usr/lib/nmbd/kit/units/nmb-ookla.service",
		"usr/lib/nmbd/kit/sysusers/nmb-bot.conf", "etc/systemd/system/nmb-components.path",
		"etc/systemd/system/nmb-components.service", "etc/systemd/system/nmbd.service", "var/lib/nmb-components",
		// ADDONS-FIX: the shipped add-on files
		"usr/lib/nmbd/addons/theme/navy.json", "usr/lib/nmbd/addons/theme/gaming-router.nmbtheme",
		"usr/lib/nmbd/addons/theme/classic-router.nmbtheme", "usr/lib/nmbd/addons/cli/pastel-pink-blue.json"} {
		if _, err := os.Stat(filepath.Join(r.root, p)); err != nil {
			t.Errorf("kit: %v", err)
		}
	}
	if fi, err := os.Stat(filepath.Join(r.root, "var/lib/nmbd/components")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("request folder: %v %v", fi, err)
	}
	for _, want := range []string{"would run: /usr/lib/nmbd/nmb-components-apply install bot", "would run: /usr/lib/nmbd/nmb-components-apply install iperf3-client"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("missing %q:\n%s", want, r.out)
		}
	}
	if strings.Contains(r.out, "apply enable") {
		t.Error("a part was enabled although nmbd was not started")
	}
	r.noPassword(t)
	stubLog, _ := os.ReadFile(r.log)
	if !strings.Contains(string(stubLog), "systemctl enable nmbd.service nmb-components.path") {
		t.Errorf("units not enabled:\n%s", stubLog)
	}
	r.run(t, "uninstall.sh", "--root", r.root)
	if r.code != 0 || !strings.Contains(r.out, "equals the pre-install record") {
		t.Fatalf("way back: exit %d:\n%s", r.code, r.out)
	}
	if _, err := os.Stat(filepath.Join(r.root, "usr/lib/nmbd")); err == nil {
		t.Error("the kit stayed after the way back")
	}
}

// Owner 2026-12-03: admin/admin is the factory login with a forced change; the kit never sets,
// asks for or writes a password.
func (r *kitRun) noPassword(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(r.root, "etc/nmb/web-login")); err == nil {
		t.Error("the install wrote a web login")
	}
	conf, _ := os.ReadFile(filepath.Join(r.root, "etc/nmb/nmb.conf"))
	for _, l := range strings.Split(string(conf), "\n") {
		if l = strings.TrimSpace(l); !strings.HasPrefix(l, "#") && strings.Contains(strings.ToLower(l), "password") {
			t.Errorf("nmb.conf sets a password: %s", l)
		}
	}
	if strings.Contains(r.out, "--web-password") {
		t.Error("the run set a web password")
	}
	for _, s := range []string{"install.sh", "install-steps.sh", "base-steps.sh", "enable.sh", "update.sh", "lib.sh", "choose.sh"} {
		b, _ := os.ReadFile(filepath.Join(installDir, s)) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		if strings.Contains(string(b), "--web-password") || strings.Contains(string(b), "read -rs") {
			t.Errorf("%s sets or asks for a password", s)
		}
	}
}

// On an ostree system the binaries go to /usr/local/bin and the kit to /usr/local/lib/nmbd,
// and the units name those places.
func TestInstallerOstreePaths(t *testing.T) {
	r := newKitTree(t, "ID=bazzite\nVERSION_ID=45\n", allBins...)
	writeT(t, filepath.Join(r.root, "run/ostree-booted"), "", 0o644)
	r.install(t, "--none", "--no-start")
	if r.code != 0 {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
	unit, err := os.ReadFile(filepath.Join(r.root, "etc/systemd/system/nmb-components.service"))
	if err != nil || !strings.Contains(string(unit), "ExecStart=/usr/local/lib/nmbd/nmb-components-apply") {
		t.Errorf("helper unit: %v\n%s", err, unit)
	}
	for _, p := range []string{"usr/local/bin/nmbd", "usr/local/lib/nmbd/kit/bin/nmb-bot"} {
		if _, err := os.Stat(filepath.Join(r.root, p)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.root, "usr/bin/nmbd")); err == nil {
		t.Error("nmbd in /usr/bin on ostree")
	}
}

// The tested distributions pass the os check; another one is refused.
func TestInstallerTestedOS(t *testing.T) {
	for rel, ok := range map[string]bool{
		"ID=almalinux\nVERSION_ID=\"10.1\"\n": true, "ID=rhel\nVERSION_ID=\"10.0\"\n": true,
		"ID=fedora\nVERSION_ID=43\n": true, ubuntu: true, "ID=bazzite\nVERSION_ID=45\n": true,
		"PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\n": true,
		"ID=debian\nVERSION_ID=\"12\"\n":                                               false, "ID=almalinux\nVERSION_ID=\"9.5\"\n": false,
	} {
		r := newKitTree(t, rel, allBins...)
		r.install(t, "--none", "--dry-run")
		if got := strings.Contains(r.out, "check ok:   os:"); got != ok || (r.code == 0) != ok {
			t.Errorf("%q: os ok %v exit %d, want %v:\n%s", rel, got, r.code, ok, r.out)
		}
	}
}

// enable.sh: a bad host is refused; the section is written once; no password.
func TestEnableScript(t *testing.T) {
	r := newKitTree(t, ubuntu, allBins...)
	writeT(t, filepath.Join(r.root, "etc/nmb/nmb.conf"), "[web]\nenabled = true\n", 0o644)
	r.run(t, "enable.sh", "--root", r.root, "--iperf-host", "a;b")
	if r.code != 1 {
		t.Fatalf("bad host accepted:\n%s", r.out)
	}
	r.run(t, "enable.sh", "--root", r.root, "--iperf-host", "iperf.example.net")
	r.run(t, "enable.sh", "--root", r.root)
	conf, _ := os.ReadFile(filepath.Join(r.root, "etc/nmb/nmb.conf"))
	if r.code != 0 || strings.Count(string(conf), "[iperf]") != 1 || !strings.Contains(string(conf), "target_host = iperf.example.net") {
		t.Fatalf("exit %d, conf:\n%s\n%s", r.code, conf, r.out)
	}
	r.noPassword(t)
}

// Security: nmbd owns /var/lib/nmbd; a link at its request folder is refused before any change,
// so root's chmod and chown never follow it.
func TestInstallerRefusesLinkedRequestFolder(t *testing.T) {
	r := newKitTree(t, ubuntu, allBins...)
	if err := os.MkdirAll(filepath.Join(r.root, "var/lib/nmbd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(r.root, "var/lib/nmbd/components")); err != nil {
		t.Fatal(err)
	}
	r.install(t, "--none", "--no-start")
	if r.code != 1 || !strings.Contains(r.out, "check FAIL: request folder") || !strings.Contains(r.out, "nothing was changed") {
		t.Fatalf("exit %d:\n%s", r.code, r.out)
	}
}
