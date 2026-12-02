package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ntpHook is the package's hotplug script of busybox ntpd's events (FIX-clock).
const ntpHook = "etc/hotplug.d/ntp/90-nmbd"

// runNTPHook runs a copy of the hook, its marker moved into dir, the way hotplug-call runs it:
// sourced by sh with ACTION and ntpd's variables in the environment.
func runNTPHook(t *testing.T, dir string, env ...string) {
	t.Helper()
	const line = "marker=/var/run/nmb-ntp-synced\n"
	src := readPkgFile(t, ntpHook)
	if strings.Count(src, line) != 1 {
		t.Fatalf("%s: the marker line %q is not there once", ntpHook, line)
	}
	hook := filepath.Join(t.TempDir(), "90-nmbd")
	if err := os.WriteFile(hook, []byte(strings.Replace(src, line, "marker="+filepath.Join(dir, "m")+"\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `. "$1"`, "sh", hook) // #nosec G204 -- the test's own copy of the hook
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("%v: %v, output %q", env, err, out)
	}
}

// FIX-clock: a stratum from 1 to 15 writes the marker (root's umask aside, rw-r--r--); unsync,
// stratum 16, a stratum that is missing or not a plain number removes it; other events leave it.
func TestNTPHotplugMarker(t *testing.T) {
	cases := []struct {
		name    string
		before  bool
		env     []string
		present bool
	}{
		{"stratum 2", false, []string{"ACTION=stratum", "stratum=2"}, true},
		{"periodic 15", false, []string{"ACTION=periodic", "stratum=15"}, true},
		{"step 1", false, []string{"ACTION=step", "stratum=1", "offset=-3.2"}, true},
		{"stratum 16", true, []string{"ACTION=stratum", "stratum=16"}, false},
		{"stratum 0", true, []string{"ACTION=stratum", "stratum=0"}, false},
		{"stratum 001", true, []string{"ACTION=stratum", "stratum=001"}, false},
		{"stratum not a number", true, []string{"ACTION=stratum", "stratum=2;x"}, false},
		{"stratum negative", true, []string{"ACTION=periodic", "stratum=-1"}, false},
		{"stratum missing", true, []string{"ACTION=stratum"}, false},
		{"stratum missing, no marker", false, []string{"ACTION=periodic"}, false},
		{"unsync", true, []string{"ACTION=unsync", "stratum=3"}, false},
		{"another event", true, []string{"ACTION=other", "stratum=16"}, true},
		{"no event", false, []string{"stratum=3"}, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		m := filepath.Join(dir, "m")
		if c.before {
			if err := os.WriteFile(m, []byte("stratum=4\n"), 0o644); err != nil { // #nosec G306 -- the marker's own mode
				t.Fatal(err)
			}
		}
		runNTPHook(t, dir, c.env...)
		fi, err := os.Lstat(m)
		if (err == nil) != c.present {
			t.Errorf("%s: marker present %v, want %v", c.name, err == nil, c.present)
			continue
		}
		if err == nil && (!fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0) {
			t.Errorf("%s: marker mode %v", c.name, fi.Mode())
		}
		if _, err := os.Lstat(m + ".tmp"); err == nil {
			t.Errorf("%s: the temporary file is left", c.name)
		}
	}
}
