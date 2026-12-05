//go:build !router

package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
)

// The system modes (fix round 2 of P-10a-1): exactly one of nmbd's commands without --root,
// --json only beside --status; anything else is the usage line and code 2, nothing is run.
func TestSystemModesParse(t *testing.T) {
	for _, m := range systemModes() {
		mode, js, ok := parseSystem([]string{"--" + m})
		if !ok || mode != m || js {
			t.Errorf("--%s: %q %v %v", m, mode, js, ok)
		}
	}
	if mode, js, ok := parseSystem([]string{"--status", "--json"}); !ok || mode != modeStatus || !js {
		t.Errorf("--status --json: %q %v %v", mode, js, ok)
	}
	for _, args := range [][]string{nil, {"--json"}, {"--outages", "--json"}, {"--status", "--results"},
		{"--speedtest", "--speedtest-direct"}, {"--status", "x"}, {"--seconds", "10"}, {"--daemon"}, {"--web-password", "--web-password-clear"}} {
		if _, _, ok := parseSystem(args); ok {
			t.Errorf("%q was taken", args)
		}
		var out, errOut bytes.Buffer
		clk := clock.New(nil, nil)
		if code := run(args, &out, &errOut, sandbox.Unsupported, clk, clk.Mono()); code != exitUsage || out.Len() != 0 || !strings.Contains(errOut.String(), marker) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
		}
	}
}

func TestHasRoot(t *testing.T) {
	for _, args := range [][]string{{"--root", "/x"}, {"-root=/x"}, {"--seconds", "5", "--root=/x"}} {
		if !hasRoot(args) {
			t.Errorf("%q has a root", args)
		}
	}
	if hasRoot([]string{"--status", "--rootx"}) {
		t.Error("--rootx is no root")
	}
}

// readTool reads a script of tools/general.
func readTool(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../" + name) // #nosec G304 -- a fixed file of the repository
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Findings F1 and F1-trace-direct-mode-after-merge: the workload's direct mode runs the
// foreground LibreSpeed run by its name since the flag split (--speedtest-direct; --speedtest is
// the daemon's client), and finding F2-trace-root-passwd-path: it runs root's clients, which
// read /etc/passwd, each traced under a name that seccomp.sh's lists are checked against, and
// each a command the helper's system modes take (under QEMU user mode the helper stands in for
// nmbd, which refuses there).
func TestWorkloadCoversTheShippedModes(t *testing.T) {
	work, gate := readTool(t, "seccomp-workload.sh"), readTool(t, "seccomp.sh")
	if !strings.Contains(work, "readonly DIRECT_ARG=${NMB_DIRECT_ARG:---speedtest-direct}") {
		t.Error("the direct mode's default is not --speedtest-direct")
	}
	if !strings.Contains(work, "/etc/passwd") || !strings.Contains(work, "\t\troot_clients\n") {
		t.Error("the direct mode runs no root client on a made-up /etc/passwd")
	}
	traces := regexp.MustCompile(`readonly TRACES='([^']*)'`).FindStringSubmatch(gate)
	if traces == nil {
		t.Fatal("no TRACES in seccomp.sh")
	}
	listed := map[string]bool{}
	for _, n := range strings.Fields(traces[1]) {
		listed[n] = true
	}
	want := map[string]string{"rootwebset": "web-password", "rootstatus": "status", "rootoutages": "outages",
		"rootresults": "results", "rootspeed": "speedtest", "rootcancel": "speedtest-cancel", "direct": "speedtest-direct"}
	for name, mode := range want {
		if !listed[name] {
			t.Errorf("trace %s is not in seccomp.sh's TRACES", name)
		}
		if !strings.Contains(work, name+":--"+mode) && !strings.Contains(work, "traced "+name+" --"+mode) &&
			!strings.Contains(work, "traced "+name+` "$DIRECT_ARG"`) {
			t.Errorf("the workload does not run %s as --%s", name, mode)
		}
		if m, _, ok := parseSystem([]string{"--" + mode}); !ok || m != mode {
			t.Errorf("the helper does not take --%s", mode)
		}
	}
	// traced under QEMU through the helper, enforced on a real kernel with the shipped nmbd
	if !strings.Contains(gate, `seccomp-workload.sh direct "$WORK/root" "$OUT" "$OUT/fullprobe"`) ||
		!strings.Contains(gate, `seccomp-workload.sh direct "$WORK/root" "$OUT" "$OUT/nmbd"`) {
		t.Error("seccomp.sh does not trace the direct mode with the helper and enforce it with nmbd")
	}
}
