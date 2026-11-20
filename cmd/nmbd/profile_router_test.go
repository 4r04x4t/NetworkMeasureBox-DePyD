//go:build router

package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"nmb/internal/sandbox"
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

// B-R02: in every state but Installed the daemon body is not entered, the exact line goes to
// stderr and the exit code is 1; with the filter installed the body's code is the exit code.
func TestDaemonModeRequiresTheFilter(t *testing.T) {
	const bodyCode = 41
	cases := []struct {
		state    sandbox.State
		wantLine string
	}{
		{sandbox.Disabled, refusalLine("disabled")},
		{sandbox.Unsupported, refusalLine("unsupported")},
		{sandbox.Failed, refusalLine("failed")},
		{sandbox.State(99), refusalLine("state(99)")},
		{sandbox.Installed, ""},
	}
	for _, c := range cases {
		entered := 0
		var errOut bytes.Buffer
		code := daemonMode(c.state, &errOut, func() int { entered++; return bodyCode })
		wantCode, wantEntered := exitFailure, 0
		if c.wantLine == "" {
			wantCode, wantEntered = bodyCode, 1
		}
		if code != wantCode || entered != wantEntered || errOut.String() != c.wantLine {
			t.Errorf("state %s: exit %d, body entered %d times, stderr %q; want %d, %d, %q",
				c.state, code, entered, errOut.String(), wantCode, wantEntered, c.wantLine)
		}
	}
}

// B-R02 on the real entry: --daemon through run and startDaemon in a state without the filter
// writes the line and nothing else, and returns 1. (Under go test the filter is never
// installed, so the body, which would open the run folder, must not be reached.)
func TestStartDaemonRefusesWithoutFilter(t *testing.T) {
	for _, state := range []sandbox.State{sandbox.Disabled, sandbox.Unsupported, sandbox.Failed} {
		var out, errOut bytes.Buffer
		daemon := func(stdout, stderr io.Writer) int { return startDaemon(state, stdout, stderr) }
		code := run([]string{"--daemon"}, &out, &errOut, fakeInfo, daemon)
		if code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine(state.String()) {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state, code, out.String(), errOut.String())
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

// B-R02 through the whole program (verifier finding 2): entry with the router profile's own
// startDaemon and an install that did not install the filter writes the exact refusal line to
// stderr, nothing to stdout, and returns 1, in every such state. (With the filter installed the
// real daemon body would run on the router's run folder; that path is daemonMode's own test
// and the guest's.)
func TestEntryRefusesTheDaemonWithoutTheFilter(t *testing.T) {
	for _, state := range []sandbox.State{sandbox.Disabled, sandbox.Unsupported, sandbox.Failed, sandbox.State(99)} {
		rec := &recSystem{state: state}
		sys := rec.system()
		sys.daemon = startDaemon
		var out, errOut bytes.Buffer
		code := entry(sys, []string{"--daemon"}, &out, &errOut)
		if code != exitFailure || out.Len() != 0 || errOut.String() != refusalLine(state.String()) {
			t.Errorf("state %s: exit %d, stdout %q, stderr %q", state, code, out.String(), errOut.String())
		}
	}
}
