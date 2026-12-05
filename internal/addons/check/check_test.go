//go:build !router

package check

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/addons/format"
)

func run(in string) (int, string) {
	var out bytes.Buffer
	code := Run(strings.NewReader(in), &out)
	return code, out.String()
}

func TestRun(t *testing.T) {
	file, err := os.ReadFile("../../../addons/theme/navy.json")
	if err != nil {
		t.Fatal(err)
	}
	if code, out := run(string(Request(format.KindTheme, len(file))) + string(file)); code != ExitAccepted || !strings.Contains(out, "accepted\nnavy\n") {
		t.Fatalf("accepted: %d %q", code, out)
	}
	if code, out := run(string(Request(format.KindTheme, 1)) + "x"); code != ExitRefused || !strings.HasSuffix(out, "refused\n6 0\n") {
		t.Fatalf("refused: %d %q", code, out)
	}
	for _, bad := range []string{"", "nmb-addon-check/1 colors 1\nx", "nmb-addon-check/1 theme 2050\n", "nmb-addon-check/1 theme 01\nx",
		"nmb-addon-check/1 theme 5\nx", "nmb-addon-check/2 theme 1\nx", strings.Repeat("a", 100) + "\n", "nmb-addon-check/1 theme -1\n"} {
		if code, out := run(bad); code != ExitBad || out != "" {
			t.Errorf("%.40q: %d %q", bad, code, out)
		}
	}
}

// unitKeys reads Key=Value lines of a unit file.
func unitKeys(t *testing.T, name string) map[string]string {
	f, err := os.Open(filepath.Join("../../../packaging/systemd", name)) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(l, "#") {
			if _, dup := out[k]; dup {
				t.Fatalf("%s: %s twice", name, k)
			}
			out[k] = v
		}
	}
	return out
}

// The checker's sandbox: the keys the protection rests on (brief P-09 5.2).
func TestCheckerUnit(t *testing.T) {
	s := unitKeys(t, "nmb-addon-check@.service")
	want := map[string]string{"ExecStart": "/usr/bin/nmbd --addon-check", "StandardInput": "socket", "StandardOutput": "socket",
		"StandardError": "null", "Environment": "GOMAXPROCS=1", "DynamicUser": "yes", "PrivateNetwork": "yes",
		"RestrictAddressFamilies": "none", "NoNewPrivileges": "yes", "CapabilityBoundingSet": "", "ProtectSystem": "strict",
		"LimitCPU": "2", "LimitFSIZE": "0", "LimitCORE": "0", "MemoryMax": "64M", "MemorySwapMax": "0", "RuntimeMaxSec": "5",
		"SystemCallErrorNumber": "EPERM", "MemoryDenyWriteExecute": "yes"}
	for k, v := range want {
		if s[k] != v {
			t.Errorf("checker unit: %s=%q, want %q", k, s[k], v)
		}
	}
	for _, call := range []string{"openat", "open", "socket", "connect", "ptrace", "creat", "linkat", "renameat"} {
		if !strings.Contains(" "+strings.TrimPrefix(s["SystemCallFilter"], "~")+" ", " "+call+" ") || !strings.HasPrefix(s["SystemCallFilter"], "~") {
			t.Errorf("checker unit: %s not refused", call)
		}
	}
	for _, k := range []string{"User", "AmbientCapabilities=", "ReadWritePaths", "StateDirectory", "RuntimeDirectory"} {
		if v, ok := s[k]; ok && v != "" {
			t.Errorf("checker unit: %s set", k)
		}
	}
	sock := unitKeys(t, "nmb-addon-check.socket")
	for k, v := range map[string]string{"ListenStream": "/run/nmb-addon-check/check.sock", "SocketUser": "nmbd", "SocketMode": "0600", "Accept": "yes"} {
		if sock[k] != v {
			t.Errorf("checker socket: %s=%q, want %q", k, sock[k], v)
		}
	}
}

// A theme package (P-09t) is read up to PackageLimit; the verdict carries the canonical sheet.
func TestRunPackage(t *testing.T) {
	file, err := os.ReadFile("../../../addons/theme/navy.json")
	if err != nil {
		t.Fatal(err)
	}
	m := strings.Replace(strings.TrimRight(string(file), "\n"), `"nmb-theme/1"`, `"nmb-theme/2"`, 1)
	m = strings.Replace(m, `"tokens": 1`, `"tokens": 1, "layout": "side"`, 1)
	pkg := m + format.CSSSeparator + strings.Repeat(".a { b: c }\n", 900)
	code, out := run(string(Request(format.KindTheme, len(pkg))) + pkg)
	r, rerr := format.ReadVerdict(format.KindTheme, []byte(out))
	if code != ExitAccepted || rerr != nil || !r.Theme.Package || !strings.HasPrefix(r.Theme.CSS, ".a{b: c}\n") {
		t.Fatalf("package: %d %v %.80q", code, rerr, out)
	}
	if code, _ := run("nmb-addon-check/1 theme " + strconv.Itoa(format.PackageLimit+2) + "\n"); code != ExitBad {
		t.Fatalf("a length over the package limit: %d", code)
	}
}
