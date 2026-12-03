//go:build !router

package fulld

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/testbed/host"
)

// cliBed: places on the test bed's folders, root's nmb.conf allowing the page's settings and
// holding a secret, and the deps of a caller who is "root" (the test's user).
func cliBed(t *testing.T) ConfigDeps {
	t.Helper()
	p := bedPlaces(t)
	conf, err := host.Layout(t).Dir(host.RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	p.ConfFolder = conf
	if err := os.Mkdir(filepath.Join(p.StateRoot, folderName), stateMode); err != nil {
		t.Fatal(err)
	}
	text := "[web]\nenabled = true\nactions = all\n[iperf]\nduration = 12\n[telegram]\ntoken = 123456:ABCdefGhIJKlmnoPQRstuVWXyz0123456789\n"
	if err := os.WriteFile(filepath.Join(conf, "nmb.conf"), []byte(text), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
		t.Fatal(err)
	}
	return ConfigDeps{Places: p, UID: int(p.RootUID), Clock: clock.New(nil, nil), testRoot: true}
}

func runConfig(d ConfigDeps, op ConfigOp, arg string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Config(d, op, arg, &out, &errOut)
	return code, out.String(), errOut.String()
}

// Root only: another uid is refused before anything is read.
func TestConfigCLI_RootOnly(t *testing.T) {
	d := cliBed(t)
	d.UID++
	if code, out, errOut := runConfig(d, ConfigList, ""); code != 1 || out != "" || !strings.Contains(errOut, "root only") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	d = cliBed(t)
	d.testRoot = false // the test's user is not uid 0
	if os.Getuid() != 0 {
		if code, _, _ := runConfig(d, ConfigGet, "iperf.duration"); code != 1 {
			t.Fatal("a non-zero uid passed as root")
		}
	}
}

// --config-list prints sections with descriptions; a secret only as set.
func TestConfigCLI_List(t *testing.T) {
	d := cliBed(t)
	code, out, errOut := runConfig(d, ConfigList, "")
	if code != 0 || !strings.Contains(out, "[iperf] ") || !strings.Contains(out, "iperf.duration  (settable") ||
		!strings.Contains(out, "value: 12 (file)") || !strings.Contains(out, "not in this build") {
		t.Fatalf("%d %q", code, errOut)
	}
	if strings.Contains(out, "ABCdef") {
		t.Fatal("a secret printed")
	}
	if code, out, _ := runConfig(d, ConfigList, "iperf"); code != 0 || strings.Contains(out, "[speedtest]") {
		t.Fatalf("section: %d", code)
	}
	if code, _, _ := runConfig(d, ConfigList, "no_such"); code != 1 {
		t.Fatal("unknown section")
	}
	if code, _, _ := runConfig(d, ConfigList, "../etc"); code != 2 {
		t.Fatal("bad section name")
	}
}

// --config-get: one key; a secret shown as set, never its text.
func TestConfigCLI_GetSecret(t *testing.T) {
	d := cliBed(t)
	code, out, _ := runConfig(d, ConfigGet, "telegram.token")
	if code != 0 || strings.Contains(out, "ABCdef") || !strings.Contains(out, "not in this build") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, _ = runConfig(d, ConfigGet, "iperf_direction"); code != 0 || !strings.Contains(out, "one of both, download, upload") {
		t.Fatalf("by api name: %d %q", code, out)
	}
}

// --config-set: written to the override file the web uses (the daemon's owner, 0600); refused
// values and keys write nothing and are never echoed.
func TestConfigCLI_Set(t *testing.T) {
	d := cliBed(t)
	code, out, errOut := runConfig(d, ConfigSet, "iperf.target_port=5300")
	if code != 0 || !strings.Contains(out, "saved") || strings.Contains(out, "5300") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	file := filepath.Join(d.Places.StateRoot, folderName, "web-settings.conf")
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("override: %v %v", st, err)
	}
	if _, out, _ = runConfig(d, ConfigGet, "iperf.target_port"); !strings.Contains(out, "value: 5300 (web)") {
		t.Fatalf("read back: %q", out)
	}
	for arg, want := range map[string]string{
		"iperf.target_port=99999":                       "invalid_value",
		"telegram.token=123:secretsecret":               "not_settable",
		"web.trusted_interfaces=eth0":                   "not_settable",
		"no.key=1":                                      "unknown_key",
		"iperf.target_port":                             "want key=value",
		"iperf.target_port=1\x1b[2J":                    "bad_value_text",
		strings.Repeat("a", 65) + "=1":                  "want key=value",
		"iperf.target_port=" + strings.Repeat("1", 513): "bad_value_text",
	} {
		code, out, errOut := runConfig(d, ConfigSet, arg)
		if code == 0 || out != "" || !strings.Contains(errOut, want) || strings.Contains(errOut, "secretsecret") || strings.Contains(errOut, "99999") {
			t.Errorf("%q: %d %q %q", arg, code, out, errOut)
		}
	}
	if _, out, _ = runConfig(d, ConfigGet, "iperf.target_port"); !strings.Contains(out, "value: 5300 (web)") {
		t.Fatalf("changed by a refusal: %q", out)
	}
}
