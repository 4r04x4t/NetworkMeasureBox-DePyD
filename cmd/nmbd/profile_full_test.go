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
