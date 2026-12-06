//go:build !router

package components

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

type fakeSys struct {
	root   string
	calls  []string
	active map[string]bool
	fail   string // a program whose calls fail
}

func (f *fakeSys) exec(_ time.Duration, prog string, args, _ []string) ([]byte, int, error) {
	f.calls = append(f.calls, prog+" "+strings.Join(args, " "))
	if prog == f.fail {
		return nil, 1, errors.New("failed")
	}
	if prog == Systemctl && len(args) > 0 {
		unit := args[len(args)-1]
		switch args[0] {
		case "--quiet": // cat: loaded when the unit file is there
			if _, err := os.Stat(filepath.Join(f.root, UnitDir, unit)); err != nil {
				return nil, 1, errors.New("no unit")
			}
		case "is-active", "is-enabled":
			if !f.active[unit] {
				return nil, 3, errors.New("inactive")
			}
		}
	}
	if prog == Dnf || prog == AptGet || prog == RpmOstree {
		_ = os.WriteFile(filepath.Join(f.root, "usr/bin", args[len(args)-1]), []byte("x"), 0o755) // #nosec G306 -- the mode the code under test expects of a fixture
	}
	return nil, 0, nil
}

// newTree is a fake root with a kit holding every catalog file, apt as the family.
func newTree(t *testing.T, osID string) (*Applier, *fakeSys) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"usr/bin", "usr/sbin", "usr/local/bin", "etc/systemd/system", "etc/sysusers.d", "var/lib/nmb-components", "var/backups", "proc/sys/kernel/random"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
			t.Fatal(err)
		}
	}
	write(t, root, "etc/os-release", "ID="+osID+"\n")
	write(t, root, "proc/sys/kernel/random/boot_id", "boot-1\n")
	for _, kit := range []string{kitUsr, kitLocal} {
		for _, c := range Catalog() {
			for _, b := range c.Binaries {
				write(t, root, kit+"/bin/"+b, "ELF "+b)
			}
			for _, u := range c.Units {
				write(t, root, kit+"/units/"+u, "[Service]\nExecStart=/usr/bin/"+strings.TrimSuffix(u, ".service")+" --serve\n")
			}
			for _, s := range c.Sysusers {
				write(t, root, kit+"/sysusers/"+s, "u x -\n")
			}
		}
	}
	f := &fakeSys{root: root, active: map[string]bool{}}
	return &Applier{M: Machine{Root: root, UID: os.Getuid(), Exec: f.exec}, Now: func() time.Time { return t0 }}, f
}

func write(t *testing.T, root, rel, s string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}

var seq int

func want(action, id string) []byte {
	seq++
	rid := strings.Repeat("0", 15) + string(rune('a'+seq%6))
	if id == "" {
		return []byte(`{"action":"` + action + `","id":"` + rid + `","at":` + itoa(t0.Unix()) + `}`)
	}
	return []byte(`{"action":"` + action + `","component":"` + id + `","id":"` + rid + `","at":` + itoa(t0.Unix()) + `}`)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestCatalogNamesFixedAndValid(t *testing.T) {
	if !validCatalog() {
		t.Fatal("catalog holds a bad or repeated name")
	}
	for _, id := range []string{"adblock", "wireguard", "openvpn", "proxy", "iperf3-server", "bot", "ookla", "tailscale", "iperf3-client"} {
		if _, ok := Lookup(id); !ok {
			t.Errorf("%s missing", id)
		}
	}
	if c, _ := Lookup("ookla"); c.Installable() || c.Delegated != "/speed/engines" {
		t.Error("ookla must be delegated to the terms page")
	}
	for _, bad := range []string{"", "-x", ".x", "a/b", "A", "a b", "a;b", strings.Repeat("a", 65)} {
		if NameOK(bad) {
			t.Errorf("NameOK(%q)", bad)
		}
	}
}

func TestFamilyOf(t *testing.T) {
	for _, c := range []struct{ id, like, want string }{
		{"ubuntu", "debian", FamApt}, {"debian", "", FamApt}, {"fedora", "", FamDnf},
		{"almalinux", "rhel centos fedora", FamDnf}, {"rhel", "fedora", FamDnf}, {"arch", "", FamNone},
	} {
		if got := FamilyOf(c.id, c.like, false); got != c.want {
			t.Errorf("%s: %s", c.id, got)
		}
	}
	if FamilyOf("fedora", "", true) != FamOstree {
		t.Error("ostree")
	}
	id, like := ParseOSRelease([]byte("NAME=x\nID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n"))
	if id != "almalinux" || like != "rhel centos fedora" {
		t.Error(id, like)
	}
}

// The installer's catalog is the same as the Go catalog.
func TestTSVMatchesInstallerCopy(t *testing.T) {
	b, err := os.ReadFile("../../packaging/install/components.tsv")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != TSV() {
		t.Fatalf("packaging/install/components.tsv differs from Catalog; regenerate:\n%s", TSV())
	}
}

func TestParseWantRefusals(t *testing.T) {
	ok := `{"action":"install","component":"bot","id":"0123456789abcdef","at":5}`
	if _, err := ParseWant([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{
		"unknown id":     `{"action":"install","component":"sshd","id":"0123456789abcdef","at":5}`,
		"path id":        `{"action":"install","component":"../bot","id":"0123456789abcdef","at":5}`,
		"delegated":      `{"action":"install","component":"ookla","id":"0123456789abcdef","at":5}`,
		"unknown action": `{"action":"purge","component":"bot","id":"0123456789abcdef","at":5}`,
		"extra member":   `{"action":"install","component":"bot","id":"0123456789abcdef","at":5,"package":"nc"}`,
		"two objects":    ok + ok,
		"refresh with":   `{"action":"refresh","component":"bot","id":"0123456789abcdef","at":5}`,
		"bad rid":        `{"action":"install","component":"bot","id":"0123","at":5}`,
		"no time":        `{"action":"install","component":"bot","id":"0123456789abcdef"}`,
		"too long":       ok + strings.Repeat(" ", WantMax),
	} {
		if _, err := ParseWant([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestInstallPlacesFilesBacksUpAndAudits(t *testing.T) {
	a, f := newTree(t, "ubuntu")
	write(t, a.M.Root, UnitDir+"/nmb-bot.service", "old unit")
	r, done := a.Run(want(ActInstall, "bot"))
	if !done || r.Outcome != OutOK {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(a.M.Root, "usr/bin/nmb-bot")); string(b) != "ELF nmb-bot" {
		t.Error("binary not placed")
	}
	if fi, _ := os.Stat(filepath.Join(a.M.Root, "usr/bin/nmb-bot")); fi.Mode().Perm() != 0o755 {
		t.Error("binary mode", fi.Mode())
	}
	if b, _ := os.ReadFile(filepath.Join(a.M.Root, BackupDir, r.Backup, "etc_systemd_system_nmb-bot.service")); string(b) != "old unit" {
		t.Error("the earlier unit was not backed up first")
	}
	log, _ := os.ReadFile(filepath.Join(a.M.Root, StateDir, auditName))
	if !strings.Contains(string(log), "action=install component=bot outcome=ok") {
		t.Errorf("audit: %s", log)
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, Sysusers+" -- "+filepath.Join(a.M.Root, "etc/sysusers.d/nmb-bot.conf")) || !strings.Contains(joined, Systemctl+" daemon-reload") {
		t.Errorf("calls: %s", joined)
	}
	if rep, err := ReadReport(a.M.Root); err != nil || rep.RID != r.RID || rep.Family != FamApt {
		t.Errorf("report %+v %v", rep, err)
	}
	if st := find(r.Items, "bot"); st.State != StInstalled {
		t.Errorf("state %+v", st)
	}
}

func find(items []Item, id string) Item {
	for _, i := range items {
		if i.ID == id {
			return i
		}
	}
	return Item{}
}

func TestSymlinkedTargetRefused(t *testing.T) {
	a, f := newTree(t, "ubuntu")
	secret := filepath.Join(a.M.Root, "secret")
	write(t, a.M.Root, "secret", "keep")
	if err := os.Symlink(secret, filepath.Join(a.M.Root, "usr/bin/nmb-wg")); err != nil {
		t.Fatal(err)
	}
	r, _ := a.Run(want(ActInstall, "wireguard"))
	if r.Outcome != OutRefused || r.Reason != "unsafe_target" {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(secret); string(b) != "keep" { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Error("the link was followed")
	}
	if len(f.calls) > 0 && strings.Contains(strings.Join(f.calls, " "), "daemon-reload") {
		t.Error("acted after the refusal")
	}
}

func TestWritableFolderRefused(t *testing.T) {
	a, _ := newTree(t, "ubuntu")
	if err := os.Chmod(filepath.Join(a.M.Root, "etc/sysusers.d"), 0o777); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if r, _ := a.Run(want(ActInstall, "proxy")); r.Reason != "unsafe_target" {
		t.Fatalf("%+v", r)
	}
}

func TestPackagesByFamilyExactArgv(t *testing.T) {
	for osID, w := range map[string]string{
		"ubuntu":    AptGet + " -q -y --no-install-recommends install openvpn",
		"almalinux": Dnf + " -q -y install openvpn",
	} {
		a, f := newTree(t, osID)
		if r, _ := a.Run(want(ActInstall, "openvpn")); r.Outcome != OutOK {
			t.Fatalf("%s %+v", osID, r)
		}
		if !strings.Contains(strings.Join(f.calls, "\n"), w) {
			t.Errorf("%s: %v", osID, f.calls)
		}
	}
}

func TestOstreeNeedsRestartAndLocalBin(t *testing.T) {
	a, f := newTree(t, "fedora")
	write(t, a.M.Root, ostreeMark, "")
	r, _ := a.Run(want(ActInstall, "openvpn"))
	if r.Outcome != OutOK || find(r.Items, "openvpn").State != StNeedsRestart {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), RpmOstree+" install --idempotent --allow-inactive openvpn") {
		t.Error(f.calls)
	}
	u, _ := os.ReadFile(filepath.Join(a.M.Root, UnitDir, "nmb-ovpn.service"))
	if !strings.Contains(string(u), "ExecStart=/usr/local/bin/nmb-ovpn") {
		t.Errorf("unit: %s", u)
	}
}

func TestRefusalsBeforeAnyChange(t *testing.T) {
	a, f := newTree(t, "arch")
	if r, _ := a.Run(want(ActInstall, "openvpn")); r.Reason != "no_package_manager" {
		t.Errorf("%+v", r)
	}
	if r, _ := a.Run(want(ActInstall, "tailscale")); r.Reason != "needs_program" {
		t.Errorf("%+v", r)
	}
	if r, _ := a.Run(want(ActEnable, "bot")); r.Reason != "not_installed" {
		t.Errorf("%+v", r)
	}
	if r, _ := a.Run(want(ActRemove, "bot")); r.Reason != "not_installed" {
		t.Errorf("%+v", r)
	}
	if err := os.Remove(filepath.Join(a.M.Root, kitUsr, "bin/nmb-proxy")); err != nil {
		t.Fatal(err)
	}
	if r, _ := a.Run(want(ActInstall, "proxy")); r.Reason != "kit_missing" {
		t.Errorf("%+v", r)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, Systemctl+" --quiet cat") && !strings.HasPrefix(c, Systemctl+" is-") {
			t.Errorf("changing call after a refusal: %s", c)
		}
	}
}

// INSTFIX2: the bot without its secret file is refused with needs_secret (its unit would not
// start), never reported as a failure; with the file it is enabled.
func TestBotEnableNeedsSecret(t *testing.T) {
	a, f := newTree(t, "ubuntu")
	if r, _ := a.Run(want(ActInstall, "bot")); r.Outcome != OutOK {
		t.Fatalf("install: %+v", r)
	}
	f.calls = nil
	if r, _ := a.Run(want(ActEnable, "bot")); r.Outcome != OutRefused || r.Reason != "needs_secret" {
		t.Fatalf("enable without secret: %+v", r)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "enable --now") {
		t.Errorf("enabled without a secret: %v", f.calls)
	}
	write(t, a.M.Root, "etc/nmb/bot-secret", "x")
	if r, _ := a.Run(want(ActEnable, "bot")); r.Outcome != OutOK {
		t.Fatalf("enable with secret: %+v", r)
	}
	if r, _ := a.Run(want(ActDisable, "bot")); r.Outcome != OutOK {
		t.Fatalf("disable: %+v", r)
	}
}

func TestEnableRemoveAndRepeat(t *testing.T) {
	a, f := newTree(t, "ubuntu")
	a.Run(want(ActInstall, "adblock"))
	f.calls = nil
	if r, _ := a.Run(want(ActEnable, "adblock")); r.Outcome != OutOK || !strings.Contains(strings.Join(f.calls, "\n"), Systemctl+" enable --now -- nmb-adblock.service") {
		t.Fatalf("%+v %v", r, f.calls)
	}
	f.active["nmb-adblock.service"] = true
	r, _ := a.Run(want(ActRefresh, ""))
	if it := find(r.Items, "adblock"); it.State != StRunning || !it.Enabled {
		t.Errorf("%+v", it)
	}
	b := want(ActRemove, "adblock")
	if r, _ := a.Run(b); r.Outcome != OutOK || r.Backup == "" {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Lstat(filepath.Join(a.M.Root, "usr/bin/nmb-adblock")); !errors.Is(err, os.ErrNotExist) {
		t.Error("binary left")
	}
	if _, done := a.Run(b); done {
		t.Error("the same request ran twice")
	}
}

func TestStaleRequest(t *testing.T) {
	a, f := newTree(t, "ubuntu")
	a.Now = func() time.Time { return t0.Add(10 * time.Minute) }
	if r, _ := a.Run(want(ActInstall, "bot")); r.Outcome != OutStale {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(strings.Join(f.calls, " "), "sysusers") {
		t.Error("acted on a stale request")
	}
}

func FuzzParseWant(f *testing.F) {
	f.Add([]byte(`{"action":"install","component":"bot","id":"0123456789abcdef","at":5}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err != nil {
			return
		}
		if c, ok := Lookup(w.ID); w.Action != ActRefresh && (!ok || !c.Installable()) {
			t.Fatalf("accepted %q", b)
		}
	})
}
