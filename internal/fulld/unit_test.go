package fulld

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The packaging files of the full profile (brief P-10a 2.4, 5): the unit, the system user and
// the install step of the ping range. The tests read them as text; nothing is installed or
// started.

const (
	packagingDir = "../../packaging"
	unitFile     = "systemd/nmbd.service"
)

// unitKey is one "Key=Value" line of a unit file with its section.
type unitKey struct{ section, key, value string }

// readUnit parses a unit file: sections, keys and values, comments and empty lines left out.
func readUnit(t *testing.T, path string) []unitKey {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- a packaging file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var out []unitKey
	section := ""
	for n, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = line[1 : len(line)-1]
		default:
			k, v, ok := strings.Cut(line, "=")
			if !ok || section == "" {
				t.Fatalf("%s line %d: %q is no section, key or comment", path, n+1, line)
			}
			out = append(out, unitKey{section, strings.TrimSpace(k), strings.TrimSpace(v)})
		}
	}
	return out
}

func nmbdUnit(t *testing.T) []unitKey {
	t.Helper()
	return readUnit(t, filepath.Join(packagingDir, unitFile))
}

// reviewedUnit is every key of packaging/systemd/nmbd.service with its value, by section. The
// unit is exactly this (TestUnitIsTheReviewedOne): a key that is added, taken out or changed
// is a change of this list and needs a review. The comments say which requirement or fault each
// group answers.
var reviewedUnit = map[string]string{
	"Unit/Description": "NetworkMeasureBox measuring daemon (native)",
	// a start that fails is tried again after 3 s, at most five times a minute, never for ever
	"Unit/StartLimitIntervalSec": "60",
	"Unit/StartLimitBurst":       "5",
	"Service/Restart":            "on-failure",
	"Service/RestartSec":         "3s",
	// KF-0091, REQ-TS-0037: in the foreground, one command line, no helper command
	"Service/Type":      "simple",
	"Service/ExecStart": "/usr/bin/nmbd --daemon",
	// brief 2.3, REQ-AR-0048: an unprivileged user and the two folders the program expects
	"Service/User":                     "nmbd",
	"Service/RuntimeDirectory":         folderName + " " + historyFolder, // the history database's live file in RAM (S-02x)
	"Service/RuntimeDirectoryMode":     fmt.Sprintf("%04o", runMode),
	"Service/RuntimeDirectoryPreserve": "restart",                        // the crash file of a failed run must reach the next start (P-10a verify B1)
	"Service/StateDirectory":           folderName + " " + historyFolder, // its persistent copy
	"Service/StateDirectoryMode":       fmt.Sprintf("%04o", stateMode),
	"Service/UMask":                    "0077",
	// brief 2.4, 8: no privilege and no capability
	"Service/NoNewPrivileges":       "yes",
	"Service/CapabilityBoundingSet": "",
	"Service/AmbientCapabilities":   "",
	// REQ-AR-0045 and the owner's rule of 2026-12-02 (verifier finding F7): everything the
	// daemon's work allows
	"Service/ProtectSystem":           "strict",
	"Service/ReadWritePaths":          "-/var/lib/nmb-capture", // G7b: the capture folder it shares with nmb-capture (group nmbd)
	"Service/ProtectHome":             "yes",
	"Service/PrivateTmp":              "yes",
	"Service/PrivateDevices":          "yes",
	"Service/DevicePolicy":            "closed",
	"Service/ProtectProc":             "invisible",
	"Service/ProtectControlGroups":    "yes",
	"Service/ProtectKernelModules":    "yes",
	"Service/ProtectKernelTunables":   "yes",
	"Service/ProtectKernelLogs":       "yes",
	"Service/ProtectHostname":         "yes",
	"Service/RestrictAddressFamilies": "AF_UNIX AF_INET AF_INET6 AF_NETLINK", // AF_NETLINK: the web trust's address table (S-02w)
	"Service/RestrictNamespaces":      "yes",
	"Service/RestrictRealtime":        "yes",
	"Service/RestrictSUIDSGID":        "yes",
	"Service/LockPersonality":         "yes",
	"Service/MemoryDenyWriteExecute":  "yes",
	"Service/SystemCallArchitectures": "native",
	"Service/RemoveIPC":               "yes",
	// not in nmb.target while the Python version runs beside it (brief Q4)
	"Install/WantedBy": "multi-user.target",
}

// Brief 2.4, 5, 8; KF-0091, KF-0133, KF-0003, KF-0382; REQ-AR-0045, REQ-TS-0037, REQ-TS-0092,
// REQ-CL-0232 (verifier finding F8): the unit is exactly the reviewed one. Every key is in the
// list with this value and every key of the list is in the unit, once. So no key can be added
// unseen: no other unit to wait for, stop or start (After, Wants, Requires, Conflicts, Before,
// OnFailure, PartOf), no further command (ExecStartPre, ExecStartPost, ExecStopPost,
// ExecCondition, ExecReload), no environment (Environment, EnvironmentFile, PassEnvironment,
// UnsetEnvironment), no further path (ReadWritePaths, BindPaths), no group, no
// PermissionsStartOnly, no second system call filter, and no changed start limit.
func TestUnitIsTheReviewedOne(t *testing.T) {
	got := map[string]string{}
	for _, k := range nmbdUnit(t) {
		id := k.section + "/" + k.key
		if _, twice := got[id]; twice {
			t.Errorf("%s gives %s twice", unitFile, id)
		}
		got[id] = k.value
	}
	var ids []string
	for id := range reviewedUnit {
		ids = append(ids, id)
	}
	for id := range got {
		if _, ok := reviewedUnit[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		want, reviewed := reviewedUnit[id]
		have, there := got[id]
		switch {
		case !reviewed:
			t.Errorf("%s has %s=%s, which is not in the reviewed list", unitFile, id, have)
		case !there:
			t.Errorf("%s lacks %s=%s", unitFile, id, want)
		case have != want:
			t.Errorf("%s: %s=%q, reviewed %q", unitFile, id, have, want)
		}
	}
}

// KF-0133, REQ-TS-0092, REQ-CL-0232 (TestFullUnitNoWaitOnline): the reviewed unit names no
// other unit at all: nothing to wait for, and above all not the network being online; and it is
// in no target of the Python version.
func TestUnitNoWaitOnline(t *testing.T) {
	for id, v := range reviewedUnit {
		if strings.Contains(v, ".target") && id != "Install/WantedBy" || strings.Contains(v, ".service") || strings.Contains(v, "network-online") {
			t.Errorf("the reviewed unit names another unit: %s=%s", id, v)
		}
	}
	if reviewedUnit["Install/WantedBy"] != "multi-user.target" {
		t.Errorf("WantedBy=%s", reviewedUnit["Install/WantedBy"])
	}
}

// KF-0382 (TestUnitLint): no key is given twice in a section of a unit file, in every file
// below packaging/systemd.
func TestUnitLint(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(packagingDir, "systemd", "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("unit files: %v, %v", files, err)
	}
	for _, f := range files {
		seen := map[string]bool{}
		for _, k := range readUnit(t, f) {
			id := k.section + "/" + k.key
			if seen[id] {
				t.Errorf("%s gives %s twice", f, id)
			}
			seen[id] = true
		}
	}
}

// packagedFiles are the files below packaging/ with their content.
func packagedFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(packagingDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path) // #nosec G304 G122 -- a packaging file of this repository
		out[filepath.ToSlash(strings.TrimPrefix(path, packagingDir+"/"))] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Brief 2.4 and verifier finding F1: the packaged files are exactly these. There is no sysctl
// file: none that would give the ping socket to every group or narrow an administrator's range.
func TestPackagedFilesAreTheReviewedOnes(t *testing.T) {
	want := []string{"README.md", "install/choose.sh", "install/components.tsv", "install/enable.sh", "install/install-steps.sh", "install/install.sh", "install/lib.sh", "install/uninstall.sh", "install/update.sh", "nmbd-ping-range.sh", "systemd/nmb-adblock.service", "systemd/nmb-addon-check.socket", "systemd/nmb-addon-check@.service", "systemd/nmb-bot.service", "systemd/nmb-capture.path", "systemd/nmb-capture.service", "systemd/nmb-components.path", "systemd/nmb-components.service", "systemd/nmb-iperf3.service", "systemd/nmb-maint.path", "systemd/nmb-maint.service", "systemd/nmb-maint.timer", "systemd/nmb-netd.service",
		"systemd/nmb-ookla-install.service", "systemd/nmb-ookla-withdraw.service", "systemd/nmb-ookla.service", "systemd/nmb-ovpn.service", "systemd/nmb-proxy.service", "systemd/nmb-remote-revert.timer", "systemd/nmb-remote.path", "systemd/nmb-remote.service", "systemd/nmb-sysact.path", "systemd/nmb-sysact.service", "systemd/nmb-tailscale-key.service", "systemd/nmb-update.path", "systemd/nmb-update.service", "systemd/nmb-wg.service", "systemd/nmbd.service", "sysusers.d/nmb-adblock.conf", "sysusers.d/nmb-bot.conf", "sysusers.d/nmb-capture.conf",
		"sysusers.d/nmb-iperf3.conf", "sysusers.d/nmb-netd.conf", "sysusers.d/nmb-ookla.conf", "sysusers.d/nmb-ovpn.conf", "sysusers.d/nmb-proxy.conf", "sysusers.d/nmb-wg.conf", "sysusers.d/nmbd.conf", "tailscale/install-tailscale.sh", "udev/60-nmb-netd-ppp.rules"} // nmb-ookla: M-10, decision 2026-12-03; nmb-netd: N-01 5.7 (CAP_NET_ADMIN only); nmb-adblock: N-12 8 (CAP_NET_BIND_SERVICE only); nmb-bot: S-11g (no capability); nmb-wg: N-13 8 (CAP_NET_ADMIN only); udev: /dev/ppp for nmb-netd (N-pppoe); nmb-update.path/.service: P-02 root helper (owner 2026-12-04); nmb-remote.*: P-16 root helper (owner 2026-12-04); nmb-addon-check.socket/@.service: P-09s checker (no user, no network); nmb-proxy: N-11p (no capability); nmb-tailscale-key.service + tailscale/install-tailscale.sh: TS-INSTALL (owner 2026-12-04; root oneshot, no capability, AF_UNIX only); nmb-sysact.*: G1 root helper (allow-listed system actions); nmb-iperf3: G3c (no capability); nmb-ookla-install/-withdraw.service: TERMS root oneshots of the fixed nmbd --ookla-install/--ookla-withdraw, started only by nmb-sysact-apply; nmb-ovpn: N-14 (CAP_NET_ADMIN and /dev/net/tun only); nmb-components.*: COMP root helper (fixed catalog, package manager by exact argv); install/components.tsv: COMP catalog copy for the installer; install/*.sh: COMP slice 2 install kit (looks at the remote login service and port 22 only, read-only); nmb-capture.*: G7b packet capture (CAP_NET_RAW only, user nmb-capture, group nmbd)
	want := []string{"README.md", "install/choose.sh", "install/components.tsv", "install/enable.sh", "install/install-steps.sh", "install/install.sh", "install/lib.sh", "install/uninstall.sh", "install/update.sh", "nmbd-ping-range.sh", "systemd/nmb-adblock.service", "systemd/nmb-addon-check.socket", "systemd/nmb-addon-check@.service", "systemd/nmb-bot.service", "systemd/nmb-components.path", "systemd/nmb-components.service", "systemd/nmb-iperf3.service", "systemd/nmb-maint.path", "systemd/nmb-maint.service", "systemd/nmb-maint.timer", "systemd/nmb-netd.service",
		"systemd/nmb-ookla-install.service", "systemd/nmb-ookla-withdraw.service", "systemd/nmb-ookla.service", "systemd/nmb-ooni.service", "systemd/nmb-ovpn.service", "systemd/nmb-proxy.service", "systemd/nmb-remote-revert.timer", "systemd/nmb-remote.path", "systemd/nmb-remote.service", "systemd/nmb-sysact.path", "systemd/nmb-sysact.service", "systemd/nmb-tailscale-key.service", "systemd/nmb-update.path", "systemd/nmb-update.service", "systemd/nmb-wg.service", "systemd/nmbd.service", "sysusers.d/nmb-adblock.conf", "sysusers.d/nmb-bot.conf",
		"sysusers.d/nmb-iperf3.conf", "sysusers.d/nmb-netd.conf", "sysusers.d/nmb-ookla.conf", "sysusers.d/nmb-ooni.conf", "sysusers.d/nmb-ovpn.conf", "sysusers.d/nmb-proxy.conf", "sysusers.d/nmb-wg.conf", "sysusers.d/nmbd.conf", "tailscale/install-tailscale.sh", "udev/60-nmb-netd-ppp.rules"} // nmb-ookla: M-10, decision 2026-12-03; nmb-ooni: M-13 (no capability, own user, bounded memory); nmb-netd: N-01 5.7 (CAP_NET_ADMIN only); nmb-adblock: N-12 8 (CAP_NET_BIND_SERVICE only); nmb-bot: S-11g (no capability); nmb-wg: N-13 8 (CAP_NET_ADMIN only); udev: /dev/ppp for nmb-netd (N-pppoe); nmb-update.path/.service: P-02 root helper (owner 2026-12-04); nmb-remote.*: P-16 root helper (owner 2026-12-04); nmb-addon-check.socket/@.service: P-09s checker (no user, no network); nmb-proxy: N-11p (no capability); nmb-tailscale-key.service + tailscale/install-tailscale.sh: TS-INSTALL (owner 2026-12-04; root oneshot, no capability, AF_UNIX only); nmb-sysact.*: G1 root helper (allow-listed system actions); nmb-iperf3: G3c (no capability); nmb-ookla-install/-withdraw.service: TERMS root oneshots of the fixed nmbd --ookla-install/--ookla-withdraw, started only by nmb-sysact-apply; nmb-ovpn: N-14 (CAP_NET_ADMIN and /dev/net/tun only); nmb-components.*: COMP root helper (fixed catalog, package manager by exact argv); install/components.tsv: COMP catalog copy for the installer; install/*.sh: COMP slice 2 install kit (looks at the remote login service and port 22 only, read-only)
	var got []string
	for name := range packagedFiles(t) {
		got = append(got, name)
	}
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("files below packaging/: %v, reviewed %v", got, want)
	}
}

// sshWords are what no packaged file may name (standing owner rule: nothing may ever cut or
// restrict SSH on the Pi): the SSH service, a firewall tool, or a place of the network
// configuration. Whole words, any case.
var sshWords = regexp.MustCompile(`(?i)\b(ssh|sshd|dropbear|nft|nftables|iptables|ip6tables|ufw|firewalld|firewall-cmd|firewall|` +
	`netplan|networkmanager|nmcli|systemd-networkd|networkd|ifupdown|interfaces\.d|dhcpcd|wpa_supplicant|resolv\.conf|` +
	`ip_forward|rp_filter)\b|/etc/(network|netplan|NetworkManager|systemd/network|sysconfig/network|hosts)|sysctl\.d/[0-9]*-?(network|ssh)`)

// readOnlyLook is the one packaged line allowed to name the remote login service: the install
// kit's post-check, which asks systemctl whether it is active and nothing else (owner rule: the
// install checks that port 22 still answers and takes the way back when not).
func readOnlyLook(name, line string) bool {
	return name == "install/lib.sh" && strings.TrimSpace(line) == "for u in ssh.service sshd.service ssh.socket; do"
}

// The allowed line only feeds "systemctl is-active": the loop variable reaches no other command.
func TestInstallKitOnlyLooksAtRemoteLogin(t *testing.T) {
	lib := packagedFiles(t)["install/lib.sh"]
	if n := strings.Count(lib, `"$u"`); n != 1 || !strings.Contains(lib, `systemctl is-active --quiet "$u" 2>/dev/null`) {
		t.Errorf("install/lib.sh uses the service name %d times; want only systemctl is-active", n)
	}
}

// Standing owner rule (verifier finding F8): no packaged file names SSH, a firewall tool or a
// network configuration path, in a setting or in a comment, and the unit names no other
// service. The one kernel setting the install step may write is the ping range.
func TestPackagingNeverTouchesSSH(t *testing.T) {
	for name, text := range packagedFiles(t) {
		for n, line := range strings.Split(text, "\n") {
			if m := sshWords.FindString(line); m != "" && !readOnlyLook(name, line) {
				t.Errorf("packaging/%s line %d names %q: %s", name, n+1, m, line)
			}
		}
	}
	etc := func(parts ...string) string { return "/" + strings.Join(append([]string{"etc"}, parts...), "/") }
	for _, probe := range []string{"Conflicts=ssh.service", "systemctl stop sshd", "nft add rule", etc("netplan", "x.yaml"), "ufw deny 22",
		etc("NetworkManager", "conf.d"), "net.ipv4.ip_forward = 1"} {
		if sshWords.FindString(probe) == "" {
			t.Errorf("the check does not see %q: it proves nothing", probe)
		}
	}
	for name, text := range packagedFiles(t) {
		for _, line := range strings.Split(text, "\n") {
			if l := strings.TrimSpace(line); strings.HasPrefix(l, "net.") && !strings.HasPrefix(l, "net.ipv4.ping_group_range") {
				t.Errorf("packaging/%s sets another kernel network setting: %s", name, l)
			}
		}
	}
}

// settings are the lines of a packaged file that are no comment and not empty.
func settings(t *testing.T, name string) []string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(packagedFiles(t)[name], "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

// Brief 2.4, verifier finding F1: the system user of the unit is made by sysusers.d, the user
// and its own group with the id 372 asked for (never root's, never a member of another group);
// and the install step of the ping range names no range for everyone: the only setting it can
// write is "GID GID" (its cases are tools/general/ping-range-cases.sh, run by the gate).
func TestUserAndPingRange(t *testing.T) {
	if got := settings(t, "sysusers.d/nmbd.conf"); len(got) != 1 || got[0] != `u nmbd 372 "NetworkMeasureBox measuring daemon"` {
		t.Errorf("sysusers.d/nmbd.conf: %q", got)
	}
	script := packagedFiles(t)["nmbd-ping-range.sh"]
	if !strings.Contains(script, `printf 'net.ipv4.ping_group_range = %s %s\n' "$GID" "$GID"`) {
		t.Error("the install step does not write the range \"GID GID\"")
	}
	if n := strings.Count(script, "net.ipv4.ping_group_range ="); n != 1 {
		t.Errorf("the install step writes the range in %d places, want the one", n)
	}
	for _, bad := range []string{"2147483647", "ping_group_range = 0", "ping_group_range=0", "sysctl -w"} {
		if strings.Contains(script, bad) {
			t.Errorf("the install step holds %q", bad)
		}
	}
}
