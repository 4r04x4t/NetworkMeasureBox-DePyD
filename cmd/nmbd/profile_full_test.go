//go:build !router

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/sandbox"
	"nmb/internal/speed"
	"nmb/internal/speed/general"
	"nmb/internal/testbed/clock"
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
// outages clients and the two web password commands. None of them opens anything first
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
		cases = append(cases, refusalCase{state: state, args: []string{"--web-password-clear"}})
	}
	for _, c := range cases {
		rec := &recSystem{state: c.state, env: c.env}
		sys := rec.system()
		sys.daemon, sys.status, sys.results, sys.webPassword = startDaemon, startStatus, startResults, startWebPassword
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

// fullFakeEngine stands for LibreSpeed behind --speedtest: a fixed result, no network.
type fullFakeEngine struct{ calls int }

func (*fullFakeEngine) Code() string { return "librespeed" }

func (f *fullFakeEngine) Run(context.Context, speed.Request) (speed.Result, error) {
	f.calls++
	down, up := 93.5e6, 21.25e6
	return speed.Result{DownBps: &down, UpBps: &up, Usage: speed.Usage{BytesDown: 7, BytesUp: 3}}, nil
}

// M-17 wiring: through the whole program, --speedtest of the full build reaches the general
// foreground run (general.Once with this build's engines) and its JSON line reaches stdout.
func TestEntrySpeedTestRunsTheGeneralRun(t *testing.T) {
	eng := &fullFakeEngine{}
	runs := 0
	run := func(stdout, stderr io.Writer) int {
		runs++
		return general.Once(t.Context(), general.Deps{
			Clock:    clock.New(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), nil),
			Dial:     func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no network") },
			Settings: func() speedconf.Settings { return speedconf.Read(speedconf.Source{Folder: t.TempDir() + "/none"}) },
			Engines: func(speedconf.Settings) (map[string]speed.Engine, error) {
				return map[string]speed.Engine{eng.Code(): eng}, nil
			},
			Out: stdout, Stderr: stderr,
		})
	}
	for _, state := range allStates() {
		runs, eng.calls = 0, 0
		rec := &recSystem{state: state}
		sys := rec.system()
		sys.speed = func(_ sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int {
			return speedTest(run, cancel, stdout, stderr)
		}
		var out, errOut bytes.Buffer
		code := entry(sys, []string{"--speedtest"}, &out, &errOut)
		var l general.Line
		if err := json.Unmarshal(out.Bytes(), &l); err != nil || code != 0 || runs != 1 || eng.calls != 1 ||
			l.Engine != "librespeed" || !l.Measured || l.DownBps == nil || *l.DownBps != 93.5e6 {
			t.Errorf("state %s: exit %d, runs %d, engine calls %d, stdout %q (%v), stderr %q",
				state.State(), code, runs, eng.calls, out.String(), err, errOut.String())
		}
	}
}
