package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The package's own files, read from the tree build.sh packs (tools/router/files, control).
const (
	filesDir   = "../files"
	controlDir = "../control"
)

func readPkgFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(filesDir, rel)) // #nosec G304 -- the test's own fixed package paths
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// RT-1043a3 A3-R03, changed by SPD-1 round 2 (F4): the capabilities file holds all five sets, each
// empty. nmbd needs no capability: M-01's echo socket is a datagram ICMP socket
// (net.ipv4.ping_group_range), and a first SO_BINDTODEVICE on a fresh socket needs none on 5.10.
func TestCapabilitiesFile(t *testing.T) {
	var caps map[string][]string
	if err := json.Unmarshal([]byte(readPkgFile(t, "etc/capabilities/nmbd.json")), &caps); err != nil {
		t.Fatal(err)
	}
	sets := []string{"bounding", "effective", "ambient", "permitted", "inheritable"}
	if len(caps) != len(sets) {
		t.Fatalf("sets %v, want exactly %v", caps, sets)
	}
	for _, s := range sets {
		if v, ok := caps[s]; !ok || len(v) != 0 {
			t.Errorf("set %s = %v (present %v), want []", s, v, ok)
		}
	}
}

// RT-1043a3 A3-R15: no seccomp file in the package and no procd-seccomp dependency.
func TestNoProcdSeccomp(t *testing.T) {
	if _, err := os.Stat(filepath.Join(filesDir, "etc/seccomp")); !os.IsNotExist(err) {
		t.Errorf("etc/seccomp is in the package tree (err %v)", err)
	}
	if strings.Contains(pkgDepends, "seccomp") {
		t.Errorf("Depends %q names seccomp", pkgDepends)
	}
}

// RT-1043a3 A3-R21: sysupgrade keeps NMB's configuration folder.
func TestKeepFile(t *testing.T) {
	if got := readPkgFile(t, "lib/upgrade/keep.d/nmbd"); got != "/etc/nmb/\n" {
		t.Fatalf("keep.d/nmbd = %q, want \"/etc/nmb/\\n\"", got)
	}
}

// RT-1043a3 A3-R32: prerm and postinst return before anything else when IPKG_NO_SCRIPT=1.
func TestControlScriptsGuard(t *testing.T) {
	const guard = `[ "${IPKG_NO_SCRIPT}" = "1" ] && exit 0`
	for _, n := range []string{"prerm", "postinst"} {
		b, err := os.ReadFile(filepath.Join(controlDir, n)) // #nosec G304 -- the two fixed control script names
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		if len(lines) < 2 || lines[0] != "#!/bin/sh" || lines[1] != guard {
			t.Errorf("%s: second line is not the guard:\n%s", n, b)
		}
	}
}
