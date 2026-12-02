package fulld

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The packaging files of the full profile (brief P-10a 2.4, 5): the unit, the system user and
// the ping range. The tests read them as text; nothing is installed or started.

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

// value is the one value of a key of a section, "" and false when the key is missing.
func value(keys []unitKey, section, key string) (string, bool) {
	for _, k := range keys {
		if k.section == section && k.key == key {
			return k.value, true
		}
	}
	return "", false
}

func nmbdUnit(t *testing.T) []unitKey {
	t.Helper()
	return readUnit(t, filepath.Join(packagingDir, unitFile))
}

// wantKeys fails for every key of the Service section that is missing or has another value.
func wantKeys(t *testing.T, keys []unitKey, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got, ok := value(keys, "Service", k); !ok || got != v {
			t.Errorf("%s: %s=%q (set %v), want %q", unitFile, k, got, ok, v)
		}
	}
}

// KF-0091, REQ-TS-0037 (TestFullUnitForeground): the unit runs the daemon in the foreground
// (Type=simple, no PID file, no forking), with the one command line the program has for it, and
// a start that fails is tried again after 3 s, at most five times a minute.
func TestUnitForeground(t *testing.T) {
	keys := nmbdUnit(t)
	wantKeys(t, keys, map[string]string{"Type": "simple", "ExecStart": "/usr/bin/nmbd --daemon", "Restart": "on-failure", "RestartSec": "3s"})
	for _, k := range keys {
		if k.key == "PIDFile" || k.key == "ExecStartPre" || k.key == "ExecStartPost" || k.value == "forking" {
			t.Errorf("%s has %s=%s", unitFile, k.key, k.value)
		}
	}
	if v, _ := value(keys, "Unit", "StartLimitBurst"); v != "5" {
		t.Errorf("StartLimitBurst=%q", v)
	}
}

// KF-0133, REQ-TS-0092, REQ-CL-0232 (TestFullUnitNoWaitOnline): the unit does not wait for the
// network to be online; it names no other unit to wait for at all, and is in no target of the
// Python version.
func TestUnitNoWaitOnline(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(packagingDir, unitFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"network-online", "nmb.target"} {
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.Contains(line, word) {
				t.Errorf("%s names %s: %q", unitFile, word, line)
			}
		}
	}
	for _, k := range nmbdUnit(t) {
		switch k.key {
		case "After", "Wants", "Requires", "BindsTo", "PartOf":
			t.Errorf("%s has %s=%s", unitFile, k.key, k.value)
		}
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

// KF-0003 (TestFullUnitEnv): the unit gives the daemon no environment at all: no code path
// (PATH, PYTHONPATH, LD_*), no Go variable and no environment file.
func TestUnitEnv(t *testing.T) {
	for _, k := range nmbdUnit(t) {
		if strings.HasPrefix(k.key, "Environment") || k.key == "PassEnvironment" {
			t.Errorf("%s has %s=%s", unitFile, k.key, k.value)
		}
	}
}

// REQ-AR-0045 (TestFullUnitReadOnly), brief 2.4, 8: the system is read-only for the daemon
// (ProtectSystem=strict), it has no home, a private /tmp, no new privileges, an unprivileged
// user and no capability; its only writable places are the two folders systemd makes for it,
// whose names and modes are the ones the program expects (Places.Folder, stateRule).
func TestUnitReadOnly(t *testing.T) {
	keys := nmbdUnit(t)
	wantKeys(t, keys, map[string]string{
		"ProtectSystem": "strict", "ProtectHome": "yes", "PrivateTmp": "yes", "NoNewPrivileges": "yes", "User": "nmbd",
		"CapabilityBoundingSet": "", "AmbientCapabilities": "",
		"RuntimeDirectory": folderName, "RuntimeDirectoryMode": fmt.Sprintf("%04o", runMode),
		"StateDirectory": folderName, "StateDirectoryMode": fmt.Sprintf("%04o", stateMode),
	})
	for _, k := range keys {
		if k.key == "ReadWritePaths" || k.key == "Group" || k.key == "SupplementaryGroups" {
			t.Errorf("%s has %s=%s", unitFile, k.key, k.value)
		}
	}
}

// Brief 2.4: the system user of the unit is made by sysusers.d, without a fixed uid, and the
// sysctl file sets the ping range and nothing else.
func TestUserAndPingRange(t *testing.T) {
	lines := func(name string) []string {
		raw, err := os.ReadFile(filepath.Join(packagingDir, name)) // #nosec G304 -- a packaging file of this repository
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range strings.Split(string(raw), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				out = append(out, l)
			}
		}
		return out
	}
	if got := lines("sysusers.d/nmbd.conf"); len(got) != 1 || !strings.HasPrefix(got[0], "u nmbd - ") {
		t.Errorf("sysusers.d/nmbd.conf: %q", got)
	}
	if got := lines("sysctl.d/90-nmbd-ping.conf"); len(got) != 1 || got[0] != "net.ipv4.ping_group_range = 0 2147483647" {
		t.Errorf("sysctl.d/90-nmbd-ping.conf: %q", got)
	}
}
