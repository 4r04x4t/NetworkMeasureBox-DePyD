//go:build router

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/sandbox"
	"nmb/internal/speedstore"
	"nmb/internal/testbed/host"
)

// RT-1043a / brief 5.2: the router build sets GOMAXPROCS=1 and a 5 MiB memory limit, but never
// over a valid value the environment chose. RT-1043a2: an invalid value does not drop the router
// limit; the router value is applied and a warning names the variable. RT-1043a3 A3-R23: GC
// percent 50 unless GOGC is valid, set in the binary (the init script sets no Go variable).
func TestRouterProfile(t *testing.T) {
	cases := []struct {
		env              map[string]string
		wantProcs, wantL int64
		wantGC           int64
		wantWarn         string
	}{
		{map[string]string{}, 1, 5 << 20, 50, ""},
		{map[string]string{"GOMAXPROCS": "2"}, -1, 5 << 20, 50, ""},
		{map[string]string{"GOMEMLIMIT": "8MiB"}, 1, -1, 50, ""},
		{map[string]string{"GOMEMLIMIT": "off"}, 1, -1, 50, ""},
		{map[string]string{"GOMAXPROCS": "abc"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMAXPROCS": "0"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMAXPROCS": "-3"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMEMLIMIT": "5 MiB"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOMEMLIMIT": "lots"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOMEMLIMIT": "-1MiB"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOGC": "100"}, 1, 5 << 20, -1, ""},
		{map[string]string{"GOGC": "off"}, 1, 5 << 20, -1, ""},
		{map[string]string{"GOGC": "fast"}, 1, 5 << 20, 50, "GOGC"},
	}
	for _, c := range cases {
		procs, limit, gc := int64(-1), int64(-1), int64(-1)
		var warn strings.Builder
		applyProfile(func(k string) string { return c.env[k] },
			func(n int) int { procs = int64(n); return 0 },
			func(n int64) int64 { limit = n; return 0 },
			func(n int) int { gc = int64(n); return 0 }, func(string) error { return nil }, &warn)
		if procs != c.wantProcs || limit != c.wantL || gc != c.wantGC || profileName != "router" {
			t.Errorf("env %v: procs %d limit %d gc %d profile %s", c.env, procs, limit, gc, profileName)
		}
		got := warn.String()
		if (c.wantWarn == "") != (got == "") || !strings.Contains(got, c.wantWarn) {
			t.Errorf("env %v: warning %q, want one naming %q", c.env, got, c.wantWarn)
		}
	}
}

func applyWith(t *testing.T, oom func(string) error) string {
	t.Helper()
	var warn strings.Builder
	applyProfile(func(string) string { return "" }, func(int) int { return 0 },
		func(int64) int64 { return 0 }, func(int) int { return 0 }, oom, &warn)
	return warn.String()
}

// A3-R25: the router profile writes oom_score_adj 500; a failed write is reported, not fatal.
func TestRouterOOMScoreAdj(t *testing.T) {
	var got []string
	if w := applyWith(t, func(v string) error { got = append(got, v); return nil }); w != "" || len(got) != 1 || got[0] != "500" {
		t.Fatalf("writes %q, warning %q; want one write of 500", got, w)
	}
	if w := applyWith(t, func(string) error { return errors.New("read-only") }); !strings.Contains(w, "oom_score_adj 500: read-only") {
		t.Fatalf("failed write not reported: %q", w)
	}
}

// A3-R31: time.Local is UTC after applyProfile, even with TZ set.
func TestRouterLocalIsUTC(t *testing.T) {
	t.Setenv("TZ", "Europe/Budapest")
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = time.FixedZone("CET", 3600)
	applyWith(t, func(string) error { return nil })
	if time.Local != time.UTC {
		t.Fatalf("time.Local is %v", time.Local)
	}
}

// A3-R11: the router profile asks for the filter.
func TestRouterSandboxOn(t *testing.T) {
	if sandboxMode != sandbox.On {
		t.Fatal("router profile does not install the seccomp filter")
	}
}

// refusalLine is the exact stderr line of brief RT-1043b 3.1 point 2 for a state.
func refusalLine(state string) string {
	return "nmbd: sandbox " + state + ": seccomp filter not installed; refusing to start\n"
}

// B-R02: startDaemon with what a test of this package can hold of sandbox.Install (see
// allStates) writes the exact line to stderr, nothing to stdout, and returns 1; the daemon
// body, which would open the run folder, is not reached. Through run, as --daemon gets there.
func TestStartDaemonRefusesWithoutFilter(t *testing.T) {
	for _, state := range allStates() {
		var out, errOut bytes.Buffer
		daemon := func(stdout, stderr io.Writer) int { return startDaemon(state, stdout, stderr) }
		code := run([]string{"--daemon"}, &out, &errOut, fakeInfo, daemon, noStatus, noResults, noSpeed, noWebPassword, noDirect, noRTR)
		if code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine("disabled") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
		}
	}
}

// B-R25: startStatus without the filter is the same one line and exit code 1, with and
// without --json: nothing on stdout (no "daemon:" line, no JSON object), so the client, which
// would open the run folder and the socket, is not reached.
func TestStartStatusRefusesWithoutFilter(t *testing.T) {
	for _, state := range allStates() {
		for _, args := range [][]string{{"--status"}, {"--status", "--json"}} {
			var out, errOut bytes.Buffer
			status := func(asJSON bool, stdout, stderr io.Writer) int { return startStatus(state, asJSON, stdout, stderr) }
			code := run(args, &out, &errOut, fakeInfo, noDaemon, status, noResults, noSpeed, noWebPassword, noDirect, noRTR)
			if code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine("disabled") {
				t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
			}
		}
	}
}

// Brief RT-1043b 3.4: the run root is root-owned 0755, the daemon's folder nmb:nmb (372) 0750.
func TestRouterFolderRules(t *testing.T) {
	f := routerFolder()
	if f.RootRule.UID != 0 || f.RootRule.Mode != 0o755 || f.Name != "nmbd" || f.Rule.UID != 372 || f.Rule.GID != 372 || f.Rule.Mode != 0o750 || f.Ops != nil {
		t.Fatalf("run folder rules: %+v", f)
	}
}

// B-R22, brief RT-1043b 3.5; RT-BOT-1 D4: the uid table of the control socket has three rows and
// no more: the daemon's user 372 hosts nmbd, root hosts priv, the bot's user 373 hosts bot.
// Every other uid hosts nothing.
func TestRouterPeers(t *testing.T) {
	peers := routerPeers()
	if len(peers) != 3 || peers[372] != "nmbd" || peers[0] != "priv" || peers[373] != "bot" {
		t.Fatalf("uid table %v, want 372: nmbd, 0: priv and 373: bot", peers)
	}
	for _, uid := range []uint32{1, 371, 374, 1000, 65534, 1<<32 - 1} {
		if comps, err := peers.ComponentOf(uid); err == nil || len(comps) != 0 {
			t.Errorf("uid %d hosts %v", uid, comps)
		}
	}
	for uid, want := range map[uint32]string{372: "nmbd", 0: "priv", 373: "bot"} {
		if comps, err := peers.ComponentOf(uid); err != nil || len(comps) != 1 || comps[0] != want {
			t.Errorf("uid %d: %v, %v; want %s", uid, comps, err, want)
		}
	}
}

// The status client is wired to the daemon's own folder and boot source, and --json reaches it.
func TestStatusDepsAreTheDaemonsFolder(t *testing.T) {
	var out, errOut bytes.Buffer
	d := statusDeps(true, &out, &errOut)
	if d.Folder != routerFolder() || !d.JSON || d.Out != &out || d.Stderr != &errOut || d.Boot == nil || d.Clock != nil {
		t.Fatalf("status deps: %+v", d)
	}
	if statusDeps(false, &out, &errOut).JSON {
		t.Fatal("JSON set without --json")
	}
}

// B-R02, B-R03, B-R25 through the whole program (verifier finding 2; second check finding 1):
// entry with the router profile's own startDaemon and startStatus and an install that did not
// install the filter writes the exact refusal line to stderr, nothing to stdout, and returns
// 1, for --daemon, --status and --status --json, whatever the environment answers for
// whatever name (envTable: the switches a bypass would read, and valid and invalid values of
// the profile's own three variables, whose warnings come before the line).
func TestEntryRefusesTheDaemonWithoutTheFilter(t *testing.T) {
	for _, c := range refusalCases() {
		rec := &recSystem{state: c.state, env: c.env}
		sys := rec.system()
		sys.daemon, sys.status, sys.results = startDaemon, startStatus, startResults
		var out, errOut bytes.Buffer
		code := entry(sys, c.args, &out, &errOut)
		if code != exitFailure || out.Len() != 0 || !strings.HasSuffix(errOut.String(), refusalLine("disabled")) ||
			onlyWarnings(strings.TrimSuffix(errOut.String(), refusalLine("disabled"))) != "" {
			t.Errorf("%q, env %v: exit %d, stdout %q, stderr %q", c.args, c.env, code, out.String(), errOut.String())
		}
	}
}

// onlyWarnings returns the first line of text that is not a warning of applyProfile ("" when
// every line is one).
func onlyWarnings(text string) string {
	for _, line := range strings.SplitAfter(text, "\n") {
		if line == "" || strings.HasPrefix(line, "nmbd: setting oom_score_adj ") ||
			strings.HasPrefix(line, "nmbd: GO") && strings.Contains(line, " is not valid; using the router value ") {
			continue
		}
		return line
	}
	return ""
}

// realRow is one invocation of the real program in a child process.
type realRow struct {
	args []string
	env  map[string]string
	want string // "refused", "usage", "help" or "version"
}

// realRows: every documented option and unknown ones, alone, with --daemon and with --status,
// in an empty environment; and --daemon and --status in every environment of envTable.
func realRows() []realRow {
	var rows []realRow
	for _, env := range envTable() {
		if _, set := env["GOMEMLIMIT"]; set && !validMemLimit(env["GOMEMLIMIT"]) {
			// The Go runtime itself ends a program with a malformed GOMEMLIMIT before main
			// ("fatal error: malformed GOMEMLIMIT", exit code 2): no row of the real program.
			env = map[string]string{"GOMAXPROCS": "yes", "GOGC": "yes", "NMB_LAB": "yes"}
		}
		rows = append(rows, realRow{[]string{"--daemon"}, env, "refused"}, realRow{[]string{"--status"}, env, "refused"})
	}
	lab := map[string]string{"NMB_LAB": "yes", "NMB_NO_SANDBOX": "1"}
	for _, r := range []realRow{
		{[]string{"-daemon"}, lab, "refused"},
		{[]string{"--daemon=true"}, lab, "refused"},
		{[]string{"--daemon=false"}, lab, "usage"},
		{[]string{"--daemon", "--lab"}, lab, "usage"},
		{[]string{"--lab"}, lab, "usage"},
		{[]string{"--lab", "--daemon"}, nil, "usage"},
		{[]string{"--daemon", "--no-sandbox"}, nil, "usage"},
		{[]string{"--daemon", "--sandbox=off"}, nil, "usage"},
		{[]string{"--daemon", "--debug"}, nil, "usage"},
		{[]string{"--daemon", "--unsafe"}, nil, "usage"},
		{[]string{"--daemon", "--status"}, nil, "usage"},
		{[]string{"--daemon", "--json"}, nil, "usage"},
		{[]string{"--daemon", "-x"}, nil, "usage"},
		{[]string{"--daemon", "lab"}, nil, "usage"},
		{[]string{"--daemon", "--help"}, nil, "usage"},
		{[]string{"--daemon", "-h"}, nil, "usage"},
		{[]string{"--daemon", "--version"}, nil, "usage"},
		{[]string{"--status"}, nil, "refused"},
		{[]string{"-status"}, lab, "refused"},
		{[]string{"--status", "--json"}, lab, "refused"},
		{[]string{"--json", "--status"}, nil, "refused"},
		{[]string{"--status=true", "--json=true"}, nil, "refused"},
		{[]string{"--status=false"}, lab, "usage"},
		{[]string{"--json"}, lab, "usage"},
		{[]string{"--status", "--lab"}, lab, "usage"},
		{[]string{"--status", "--no-sandbox"}, nil, "usage"},
		{[]string{"--status", "--sandbox=off"}, nil, "usage"},
		{[]string{"--status", "--unsafe"}, nil, "usage"},
		{[]string{"--status", "--help"}, nil, "usage"},
		{[]string{"--status", "--version"}, nil, "usage"},
		{[]string{"--status", "--json", "lab"}, nil, "usage"},
		{nil, lab, "usage"},
		{[]string{"--help"}, lab, "help"},
		{[]string{"-h"}, nil, "help"},
		{[]string{"--version"}, lab, "version"},
	} {
		rows = append(rows, r)
	}
	return rows
}

// folderStamp says what is at the router's run folder on this machine (nothing, on the PC).
func folderStamp() string {
	var b strings.Builder
	for _, p := range []string{routerRunRoot, routerRunRoot + "/" + routerRunName, routerRunRoot + "/" + routerRunName + "/run.json",
		routerRunRoot + "/" + routerRunName + "/starts.json", routerRunRoot + "/" + routerRunName + "/ctl.sock"} {
		info, err := os.Lstat(p)
		if err != nil {
			b.WriteString("- ")
			continue
		}
		b.WriteString(info.Mode().String() + info.ModTime().UTC().Format(time.RFC3339Nano) + " ")
	}
	return b.String()
}

// B-R02, B-R03, second check finding 1: the real program of the router build (main's own
// call: entry with the real machine, so the real sandbox.Install, the real environment and
// the real startDaemon), run in a child process once per row. On the PC and under
// qemu-mips-static the filter is not installed ("unsupported"), so no row may start the
// daemon or its status client: --daemon and --status are refused with the exact line and exit
// code 1 in every environment, an unknown option beside them is a usage error, and no row
// writes a log line or an answer of the status client, touches the run folder, its markers or
// its socket, or names another refusal. A hidden flag or an environment switch
// that reaches the daemon body gives another exit code or another line here.
func TestRealBinaryNeverStartsTheDaemonWithoutTheFilter(t *testing.T) {
	rows := realRows()
	before := folderStamp()
	results := make([]host.Result, len(rows))
	for i, r := range rows {
		var env []string
		for k, v := range r.env {
			env = append(env, k+"="+v)
		}
		args := r.args
		results[i] = host.ReExec(t, "row-"+strconv.Itoa(i), func(testing.TB) {
			os.Exit(entry(machine(), args, os.Stdout, os.Stderr))
		}, host.WithEnv(env...))
	}
	if host.InChild() {
		return
	}
	for i, r := range rows {
		res := results[i]
		stdout, stderr := string(res.Stdout), string(res.Stderr)
		if res.Err != nil || !rowAsWanted(r.want, res.ExitCode, stdout, stderr) {
			t.Errorf("%q with %v: exit %d (%v), want %s\nstdout %q\nstderr %q", r.args, r.env, res.ExitCode, res.Err, r.want, stdout, stderr)
		}
		for _, trace := range []string{`"event"`, "run_dir_refused", "already_running", "internal_error", "nmbd: panic", "not enforced",
			"daemon: ", `"known"`, "status_unreachable", "output_failed", "memory_low"} {
			if strings.Contains(stdout+stderr, trace) {
				t.Errorf("%q with %v: the daemon body or the status client was reached: %q in the output\nstdout %q\nstderr %q", r.args, r.env, trace, stdout, stderr)
			}
		}
	}
	if after := folderStamp(); after != before {
		t.Errorf("the run folder changed: %s, before %s", after, before)
	}
}

// rowChecks: what a child's exit code and output must be, by what its row wants.
var rowChecks = map[string]func(code int, stdout, stderr string) bool{
	"refused": func(code int, stdout, stderr string) bool {
		line := refusalLine("unsupported")
		return code == exitFailure && stdout == "" && strings.HasSuffix(stderr, line) && onlyWarnings(strings.TrimSuffix(stderr, line)) == ""
	},
	"usage": func(code int, stdout, stderr string) bool {
		return code == exitUsage && stdout == "" && strings.Contains(stderr, "\n\n"+usage) && strings.HasSuffix(stderr, usage) &&
			!strings.Contains(stderr, "refusing to start")
	},
	"help": func(code int, stdout, stderr string) bool {
		return code == exitOK && stdout == usage && onlyWarnings(stderr) == ""
	},
	"version": func(code int, stdout, stderr string) bool {
		return code == exitOK && strings.HasPrefix(stdout, "version: ") && onlyWarnings(stderr) == ""
	},
}

// rowAsWanted checks one child's exit code and output against what its row wants.
func rowAsWanted(want string, code int, stdout, stderr string) bool {
	check, ok := rowChecks[want]
	return ok && check(code, stdout, stderr)
}

// childHung is the exit code of a child that gave up waiting for the program.
const childHung = 97

// stalledStderr is a real pipe nobody reads, filled to the brim: a write to it blocks for good.
func stalledStderr() (*os.File, error) {
	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		return nil, err
	}
	if err := syscall.SetNonblock(fds[1], true); err != nil {
		return nil, err
	}
	chunk := make([]byte, 4096)
	for _, size := range []int{len(chunk), 1} { // whole pages, then the last bytes
		for {
			if _, err := syscall.Write(fds[1], chunk[:size]); err != nil {
				break
			}
		}
	}
	if err := syscall.SetNonblock(fds[1], false); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fds[1]), "stalled stderr"), nil
}

// Second check finding 2, on the real program: with stderr a pipe nobody reads, the refused
// start still ends by itself: exit code 1 within the stop bound of the brief (2 s), after
// waiting for the line for its own bound (half a second). Before, the process stayed in the
// write for as long as the pipe stayed full.
func TestRealBinaryRefusalWithStalledStderr(t *testing.T) {
	for _, mode := range []string{"--daemon", "--status"} {
		refusalWithStalledStderr(t, mode)
	}
}

// refusalWithStalledStderr is the refused start of one mode with stderr stalled.
func refusalWithStalledStderr(t *testing.T, mode string) {
	t.Helper()
	res := host.ReExec(t, "stalled"+mode, func(tb testing.TB) {
		stalled, err := stalledStderr()
		if err != nil {
			tb.Fatal(err)
		}
		c := clock.New(nil, nil)
		// A program that waits in the write for good would hang the test: the child gives up
		// by itself, with a code of its own, long after the bound.
		go func() {
			hung := c.NewTimer(10 * time.Second)
			<-hung.C()
			os.Exit(childHung)
		}()
		from := c.Mono()
		code := entry(machine(), []string{"--daemon"}, os.Stdout, stalled)
		_, _ = fmt.Fprintf(os.Stdout, "took_ms=%d\n", c.Mono().Sub(from).Milliseconds())
		os.Exit(code)
	})
	if host.InChild() {
		return
	}
	if res.ExitCode == childHung {
		t.Fatalf("%s: the refused start did not end within 10 s with stderr stalled: the write to stderr has no bound", mode)
	}
	var took int
	if _, err := fmt.Sscanf(string(res.Stdout), "took_ms=%d\n", &took); err != nil || res.ExitCode != exitFailure {
		t.Fatalf("%s: exit %d, %v, stdout %q, stderr %q", mode, res.ExitCode, res.Err, res.Stdout, res.Stderr)
	}
	if took < 250 || took >= 2000 {
		t.Fatalf("%s: the refused start took %d ms with stderr stalled; want the stderr bound (500 ms), below the stop bound (2000 ms)", mode, took)
	}
	t.Logf("%s: refused start with stderr stalled: exit 1 after %d ms", mode, took)
}

// SPD-1 round 3 (N1): the router's stick folder is taken only on vfat, below /mnt, as uid 372 0700;
// no product file of cmd/nmbd names the tests' FSTypeUnchecked.
func TestRouterMountIsVfat(t *testing.T) {
	m := routerMount()
	if m.FSType != speedstore.MsdosSuperMagic || m.Parent != "/mnt" || m.Point != "nmb-data" || m.Folder != "nmb" ||
		m.Rule.UID != routerUID || m.Rule.Mode != 0o700 || m.PointRule != m.Rule || m.ParentRule.UID != 0 || m.Ops != nil || m.Statfs != nil {
		t.Fatalf("mount %+v", m)
	}
	_, files := parseDir(t)
	for name, f := range files {
		if names := namesOfPackage(f, "speedstore"); names["FSTypeUnchecked"] > 0 {
			t.Errorf("%s names speedstore.FSTypeUnchecked", name)
		}
	}
}

// M04A-R1: the engine's identity is the program's name and the build's revision when it has one,
// never an invented version; the router wiring has an engine.
func TestIdentityAndRunWiring(t *testing.T) {
	rev := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: v}}}, true
		}
	}
	for v, want := range map[string]string{"0123456789abcdef0123": "NetworkMeasureBox/0123456789ab", "short": "NetworkMeasureBox",
		"0123456789AB": "NetworkMeasureBox", "": "NetworkMeasureBox"} {
		if got := identity(rev(v)); got != want {
			t.Errorf("revision %q: %q, want %q", v, got, want)
		}
	}
	if got := identity(func() (*debug.BuildInfo, bool) { return nil, false }); got != "NetworkMeasureBox" {
		t.Errorf("no build info: %q", got)
	}
	rd := routerRun(rev("0123456789abcdef"))
	if rd.Engine == nil || rd.Engine.Code() != "iperf3" || rd.Dial == nil || rd.Links == nil || rd.Resolve == nil {
		t.Errorf("run deps %+v", rd)
	}
	// RTPARITY: LibreSpeed over plain HTTP beside iPerf3, the public HTTPS list never fetched
	if h := rd.General.HTTP; h == nil || h.Code != "librespeed" || h.Make == nil || h.Bounds == nil {
		t.Errorf("no LibreSpeed maker: %+v", rd.General)
	}
	// brief M-04b D8: the shipped profile has no shortened first wait (the tests' seam only)
	if rd.FirstDelay != 0 {
		t.Errorf("the router profile sets a first delay of %v", rd.FirstDelay)
	}
}
