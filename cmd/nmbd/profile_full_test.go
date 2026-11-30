//go:build !router

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"nmb/internal/sandbox"
)

// Without the router tag nothing is changed.
func TestFullProfile(t *testing.T) {
	applyProfile(func(string) string { return "" },
		func(int) int { t.Fatal("GOMAXPROCS set in the full profile"); return 0 },
		func(int64) int64 { t.Fatal("memory limit set in the full profile"); return 0 },
		func(int) int { t.Fatal("GC percent set in the full profile"); return 0 },
		func(string) error { t.Fatal("oom_score_adj written in the full profile"); return nil }, io.Discard)
	if profileName != "full" || sandboxMode != sandbox.Off {
		t.Fatal(profileName)
	}
}

// B-R04: the full build refuses --daemon as a usage error (exit code 2) in every sandbox state,
// and writes nothing to stdout.
func TestFullProfileRefusesDaemon(t *testing.T) {
	for _, state := range allStates() {
		var out, errOut bytes.Buffer
		daemon := func(stdout, stderr io.Writer) int { return startDaemon(state, stdout, stderr) }
		code := run([]string{"--daemon"}, &out, &errOut, fakeInfo, daemon, noStatus, noResults, noSpeed, noWebPassword)
		if code != exitUsage || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "nmbd: --daemon is not available in this build\n") {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state.State(), code, out.String(), errOut.String())
		}
	}
}

// B-R04 through the whole program: entry with the full profile's own startDaemon and
// startStatus refuses --daemon and --status with exit code 2 whatever install returned and
// whatever the environment answers (the full build has no router daemon to ask).
func TestEntryRefusesTheDaemonInTheFullBuild(t *testing.T) {
	for _, c := range refusalCases() {
		rec := &recSystem{state: c.state, env: c.env}
		sys := rec.system()
		sys.daemon, sys.status, sys.results = startDaemon, startStatus, startResults
		var out, errOut bytes.Buffer
		code := entry(sys, c.args, &out, &errOut)
		if code != exitUsage || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "nmbd: "+c.args[0]+" is not available in this build\n") {
			t.Errorf("%q, env %v: exit %d, stdout %q, stderr %q", c.args, c.env, code, out.String(), errOut.String())
		}
	}
}

// M-17: the full build has no running test to cancel; --speedtest-cancel stays a usage error
// and writes nothing to stdout (--speedtest itself runs LibreSpeed: internal/speed/general).
func TestFullProfileRefusesSpeedTestCancel(t *testing.T) {
	for _, state := range allStates() {
		var out, errOut bytes.Buffer
		code := startSpeedTest(state, true, &out, &errOut)
		if code != exitUsage || out.Len() != 0 || !strings.HasPrefix(errOut.String(), "nmbd: --speedtest-cancel is not available in this build\n") {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state.State(), code, out.String(), errOut.String())
		}
	}
}
