//go:build !router

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/fulld"
	"nmb/internal/sandbox"
	"nmb/internal/web/login"
)

// Without the router tag nothing is changed.
func TestFullProfile(t *testing.T) {
	applyProfile(func(string) string { return "" },
		func(int) int { t.Fatal("GOMAXPROCS set in the full profile"); return 0 },
		func(int64) int64 { t.Fatal("memory limit set in the full profile"); return 0 },
		func(int) int { t.Fatal("GC percent set in the full profile"); return 0 },
		func(string) error { t.Fatal("oom_score_adj written in the full profile"); return nil }, io.Discard)
	// P-10a-1 (owner decision of 2026-12-02): the full build asks for its seccomp filter.
	if profileName != "full" || sandboxMode != sandbox.On {
		t.Fatal(profileName, sandboxMode)
	}
}

// refusalLine is the one line of a start refused for its sandbox state (brief RT-1043b 3.1
// point 2). The only states a test of this package can hold (the zero value and the outcome of
// sandbox.Install(sandbox.Off)) say "disabled"; the full build itself asks for the filter
// (sandboxMode On, package P-10a-1), and its real states are tested through the built program
// (tools/general/seccomp.sh).
const refusalLine = "nmbd: sandbox disabled: seccomp filter not installed; refusing to start\n"

// P-10a B1 (REQ-RE-0234, -0235, -0244 in their native form): in the full build --daemon is the
// daemon body behind sandbox.Require, no usage error any more. Without the proof of an installed
// filter it writes the one
// refusal line to stderr, nothing to stdout, and exits with 1; so do the status, results and
// outages clients, the two web password commands, the two speed test commands of the service and
// the foreground speed test --speedtest-direct. None of them opens anything first
// (TestFullStartsAreRequireThenRun, TestEveryUseOfTheProcessIsListed).
func TestFullModesRefuseWithoutTheFilter(t *testing.T) {
	modes := map[string]func(state sandbox.Outcome, stdout, stderr io.Writer) int{
		"--daemon":        startDaemon,
		"--status":        func(s sandbox.Outcome, o, e io.Writer) int { return startStatus(s, false, o, e) },
		"--status --json": func(s sandbox.Outcome, o, e io.Writer) int { return startStatus(s, true, o, e) },
		"--results":       func(s sandbox.Outcome, o, e io.Writer) int { return startResults(s, false, o, e) },
		"--outages":       func(s sandbox.Outcome, o, e io.Writer) int { return startResults(s, true, o, e) },
		"--web-password":  func(s sandbox.Outcome, o, e io.Writer) int { return startWebPassword(s, false, o, e) },
		"--web-password-clear": func(s sandbox.Outcome, o, e io.Writer) int {
			return startWebPassword(s, true, o, e)
		},
		"--speedtest":        func(s sandbox.Outcome, o, e io.Writer) int { return startSpeedTest(s, false, o, e) },
		"--speedtest-cancel": func(s sandbox.Outcome, o, e io.Writer) int { return startSpeedTest(s, true, o, e) },
		"--speedtest-direct": startSpeedDirect,
	}
	for name, start := range modes {
		for _, state := range allStates() {
			var out, errOut bytes.Buffer
			if code := start(state, &out, &errOut); code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine {
				t.Errorf("%s, state %s: exit %d, stdout %q, stderr %q", name, state.State(), code, out.String(), errOut.String())
			}
		}
	}
}

// The same through the whole program (TestFullModesWired, brief 7): entry with the full
// profile's own functions reaches each of them with what install returned, in every
// environment, and the refusal is the answer: exit code 1, never the usage.
func TestEntryRefusesTheDaemonInTheFullBuild(t *testing.T) {
	cases := refusalCases()
	for _, state := range allStates() {
		for _, mode := range []string{"--web-password-clear", "--speedtest", "--speedtest-cancel", "--speedtest-direct"} {
			cases = append(cases, refusalCase{state: state, args: []string{mode}})
		}
	}
	for _, c := range cases {
		rec := &recSystem{state: c.state, env: c.env}
		sys := rec.system()
		sys.daemon, sys.status, sys.results, sys.webPassword = startDaemon, startStatus, startResults, startWebPassword
		sys.speed, sys.speedDirect = startSpeedTest, startSpeedDirect
		var out, errOut bytes.Buffer
		code := entry(sys, c.args, &out, &errOut)
		if code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine {
			t.Errorf("%q, env %v: exit %d, stdout %q, stderr %q", c.args, c.env, code, out.String(), errOut.String())
		}
		if len(rec.modes) != 1 || rec.modes[0] != sandbox.On {
			t.Errorf("%q: install was asked %v, want once with On", c.args, rec.modes)
		}
	}
}

// KF-0063, KF-0490 (TestFullHelpChangesNothing, brief 5): --help in the full build exits 0 and
// writes the usage to stdout only; besides the one install call (mode On: the filter is asked
// for before any flag is read, P-10a-1) no hook of the system is reached: no daemon, no client, no build information, and
// the full profile sets no runtime limit and writes no oom_score_adj.
func TestFullHelpChangesNothing(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}} {
		rec := &recSystem{state: sandbox.Install(sandbox.Off)}
		var out, errOut bytes.Buffer
		code := entry(rec.system(), args, &out, &errOut)
		if code != exitOK || out.String() != usage || errOut.Len() != 0 {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
		}
		if len(rec.order) != 1 || rec.order[0] != "install" || len(rec.modes) != 1 || rec.modes[0] != sandbox.On {
			t.Errorf("%q: the system saw %v (install modes %v), want the one install with On", args, rec.order, rec.modes)
		}
	}
	if strings.Contains(usage, "router build only") {
		t.Error("the full build's usage still says \"router build only\"")
	}
}

// Owner decision of 2026-12-02 (verifier finding F11): --speedtest-direct, the foreground
// LibreSpeed run of package M-17, reaches the profile's function with what install returned and
// stands alone on the command line; --speedtest and --speedtest-cancel reach the service's
// client instead (TestFullStartsAreRequireThenRun holds the three bodies).
func TestEntryReachesTheDirectRun(t *testing.T) {
	for _, state := range allStates() {
		rec := &recSystem{state: state, toStdout: "row\n", code: 5}
		var out, errOut bytes.Buffer
		code := entry(rec.system(), []string{"--speedtest-direct"}, &out, &errOut)
		if code != 5 || out.String() != "row\n" || errOut.Len() != 0 || strings.Join(rec.order, " ") != "install speedDirect" ||
			len(rec.states) != 1 || rec.states[0] != state {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q, order %v", state.State(), code, out.String(), errOut.String(), rec.order)
		}
	}
	for _, args := range [][]string{{"--speedtest-direct", "--speedtest"}, {"--speedtest-direct", "--json"}, {"--speedtest-direct=x"},
		{"--speedtest-direct", "server"}, {"--daemon", "--speedtest-direct"}} {
		rec := &recSystem{state: sandbox.Install(sandbox.Off)}
		var out, errOut bytes.Buffer
		if code := entry(rec.system(), args, &out, &errOut); code != exitUsage || out.Len() != 0 || strings.Join(rec.order, " ") != "install" {
			t.Errorf("%q: exit %d, stdout %q, order %v", args, code, out.String(), rec.order)
		}
	}
}

// loginPlaces are places on folders of the test, the test's user in the place of root and of
// the daemon's user, as the web password client sees them.
func loginPlaces(t *testing.T) fulld.Places {
	t.Helper()
	dir := t.TempDir()
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- never negative on Linux
	if err := os.Mkdir(filepath.Join(dir, "nmbd"), 0o700); err != nil {
		t.Fatal(err)
	}
	return fulld.Places{WebLogin: filepath.Join(dir, "web-login"), StateRoot: dir, RootUID: uid, UID: uid, GID: gid, Known: true}
}

// TestWebPasswordRemovesOwnFile (package S-01h D3): --web-password writes root's file and
// removes the daemon's own one.
func TestWebPasswordRemovesOwnFile(t *testing.T) {
	const secret = "made-up-pass-phrase-18" // #nosec G101 -- a made-up password of this test
	p := loginPlaces(t)
	if err := os.WriteFile(p.OwnWebLogin(), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := setWebPassword(p, passwordInput(t, secret+"\n"), false, &out, &errOut); code != exitOK || out.String() != "web-login: set\n" {
		t.Fatalf("exit %d %q %q", code, out.String(), errOut.String())
	}
	if _, err := os.Lstat(p.OwnWebLogin()); !os.IsNotExist(err) {
		t.Fatal("the own file is still there")
	}
	if p.WebLoginState() != fulld.WebLoginRoot {
		t.Fatalf("state %s", p.WebLoginState())
	}
}

// TestWebPasswordClearReturnsDefault (D3): --web-password-clear removes both files; the box is
// back at the factory default with the forced change.
func TestWebPasswordClearReturnsDefault(t *testing.T) {
	p := loginPlaces(t)
	for _, f := range []string{p.OwnWebLogin(), p.WebLogin} {
		if err := os.WriteFile(f, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	if code := setWebPassword(p, passwordInput(t, ""), true, &out, &errOut); code != exitOK || out.String() != "web-login: cleared\n" {
		t.Fatalf("exit %d %q %q", code, out.String(), errOut.String())
	}
	if p.WebLoginState() != fulld.WebLoginDefault {
		t.Fatalf("state %s", p.WebLoginState())
	}
}

// passwordInput is a pipe that holds one line, as "printf ... | nmbd --web-password" gives it.
func passwordInput(t *testing.T, line string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString(line); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

// webCase is one run of setWebPassword and what it must answer.
type webCase struct {
	name                  string
	p                     fulld.Places
	in                    *os.File
	clear                 bool
	code                  int
	stdout, stderr        string
	fileBefore, fileAfter bool
}

// S-01r in the full build (REQ-RE-0244; verifier finding F4): --web-password sets the hash from
// standard input and says "web-login: set", --web-password-clear removes it and says "cleared";
// a refusal is its reason code on stderr with exit code 1 and nothing on stdout; no byte of the
// password is ever printed. Without a known daemon user no password is set (the reason System
// found is the answer, and no file is made), while clearing still works.
func TestSetWebPassword(t *testing.T) {
	const secret = "made-up-pass-phrase-17" // #nosec G101 -- a made-up password of this test, never a real one
	known := loginPlaces(t)
	unknown := loginPlaces(t)
	unknown.Known, unknown.Reason = false, fulld.ReasonStateOwner
	silent := loginPlaces(t)
	silent.Known = false
	for _, c := range []webCase{
		{name: "set", p: known, in: passwordInput(t, secret+"\n"), code: exitOK, stdout: "web-login: set\n", fileAfter: true},
		{name: "set again", p: known, in: passwordInput(t, secret+"\n"), code: exitOK, stdout: "web-login: set\n", fileBefore: true, fileAfter: true},
		{name: "too short", p: known, in: passwordInput(t, "short\n"), code: exitFailure, stderr: "web-login: refused: " + login.ClientLength + "\n", fileBefore: true, fileAfter: true},
		{name: "clear", p: known, clear: true, in: passwordInput(t, ""), code: exitOK, stdout: "web-login: cleared\n", fileBefore: true},
		{name: "unknown user", p: unknown, in: passwordInput(t, secret+"\n"), code: exitFailure, stderr: "web-login: refused: " + fulld.ReasonStateOwner + "\n"},
		{name: "unknown user without a reason", p: silent, in: passwordInput(t, secret+"\n"), code: exitFailure, stderr: "web-login: refused: " + fulld.ReasonNoUser + "\n"},
	} {
		c.run(t, secret)
	}
	// clearing with an unknown user removes the file all the same
	if err := os.WriteFile(unknown.WebLogin, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	webCase{name: "clear, unknown user", p: unknown, clear: true, in: passwordInput(t, ""), code: exitOK, stdout: "web-login: cleared\n", fileBefore: true}.run(t, secret)
}

func (c webCase) run(t *testing.T, secret string) {
	t.Helper()
	exists := func() bool { _, err := os.Lstat(c.p.WebLogin); return err == nil }
	if exists() != c.fileBefore {
		t.Fatalf("%s: login file there before: %v, want %v", c.name, exists(), c.fileBefore)
	}
	var out, errOut bytes.Buffer
	code := setWebPassword(c.p, c.in, c.clear, &out, &errOut)
	if code != c.code || out.String() != c.stdout || errOut.String() != c.stderr || exists() != c.fileAfter {
		t.Errorf("%s: exit %d, stdout %q, stderr %q, file %v; want %d, %q, %q, %v", c.name, code, out.String(), errOut.String(), exists(),
			c.code, c.stdout, c.stderr, c.fileAfter)
	}
	if strings.Contains(out.String()+errOut.String(), secret) {
		t.Errorf("%s: the password is in the output", c.name)
	}
}

// M-08 (owner, 2026-12-03): --rtr-accept and --rtr-withdraw reach the profile's consent
// command with what install returned, and each stands alone.
func TestEntryReachesRTRConsent(t *testing.T) {
	for flag, want := range map[string]string{"--rtr-accept": "install rtrConsent:false", "--rtr-withdraw": "install rtrConsent:true"} {
		rec := &recSystem{state: sandbox.Install(sandbox.Off), toStdout: "ok\n"}
		var out, errOut bytes.Buffer
		if code := entry(rec.system(), []string{flag}, &out, &errOut); code != 0 || strings.Join(rec.order, " ") != want {
			t.Errorf("%s: exit %d, order %v", flag, code, rec.order)
		}
		rec = &recSystem{state: sandbox.Install(sandbox.Off)}
		if code := entry(rec.system(), []string{flag, "--speedtest"}, &out, &errOut); code != exitUsage || strings.Join(rec.order, " ") != "install" {
			t.Errorf("%s with another option: exit %d, order %v", flag, code, rec.order)
		}
	}
}
