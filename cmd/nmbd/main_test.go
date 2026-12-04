package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"testing"

	"nmb/internal/donate"
)

const (
	referenceFile = "../../docs/cli/nmbd.md"
	// The reference holds one block per profile: the router build's and the full build's.
	helpBegin = "<!-- nmbd-help" + helpProfile + "-begin -->\n```text\n"
	helpEnd   = "```\n<!-- nmbd-help" + helpProfile + "-end -->"
)

func fakeInfo() (*debug.BuildInfo, bool) {
	return &debug.BuildInfo{
		GoVersion: "go1.27.4",
		Main:      debug.Module{Path: "nmb", Version: "v0.0.0-20261111000000-000000000000"},
		Settings:  []debug.BuildSetting{{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "amd64"}},
	}, true
}

// noDaemon stands for a build without the daemon: a usage error, as the full profile answers.
func noDaemon(_, stderr io.Writer) int {
	return usageError(stderr, errors.New("no daemon in this test"))
}

// noDirect stands for a build without the foreground speed test.
func noRTR(_ bool, _, stderr io.Writer) int {
	_, _ = io.WriteString(stderr, "rtr consent called\n")
	return 99
}

func noDirect(_, stderr io.Writer) int {
	return usageError(stderr, errors.New("no direct speed test in this test"))
}

// noResults stands for a build without the results command.
func noResults(_ bool, _, stderr io.Writer) int {
	return usageError(stderr, errors.New("no results in this test"))
}

// noStatus stands for a build without the status command, as noDaemon does for the daemon.
func noStatus(_ bool, _, stderr io.Writer) int {
	return usageError(stderr, errors.New("no status in this test"))
}

func call(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut, fakeInfo, noDaemon, noStatus, noResults, noSpeed, noWebPassword, noDirect, noRTR)
	return code, out.String(), errOut.String()
}

// B-R01: --daemon is an option, alone on the line: with it and nothing else the profile's daemon
// function is called once and its code is the exit code; with any other option or argument the
// daemon is not entered and the use is refused.
func TestDaemonOptionAloneOnTheLine(t *testing.T) {
	const daemonCode = 37
	cases := []struct {
		args      []string
		wantCalls int
		wantCode  int
	}{
		{[]string{"--daemon"}, 1, daemonCode},
		{[]string{"-daemon"}, 1, daemonCode},
		{[]string{"--daemon", "--help"}, 0, exitUsage},
		{[]string{"--help", "--daemon"}, 0, exitUsage},
		{[]string{"--daemon", "-h"}, 0, exitUsage},
		{[]string{"--daemon", "--version"}, 0, exitUsage},
		{[]string{"--daemon", "extra"}, 0, exitUsage},
		{[]string{"--daemon", "--bogus"}, 0, exitUsage},
		{[]string{"--daemon=maybe"}, 0, exitUsage},
		{[]string{"--daemon", "--status"}, 0, exitUsage},
		{[]string{"--status", "--daemon"}, 0, exitUsage},
		{[]string{"--daemon", "--json"}, 0, exitUsage},
		{[]string{"--help"}, 0, exitOK},
	}
	for _, c := range cases {
		calls := 0
		var out, errOut bytes.Buffer
		code := run(c.args, &out, &errOut, fakeInfo, func(_, _ io.Writer) int { calls++; return daemonCode }, noStatus, noResults, noSpeed, noWebPassword, noDirect, noRTR)
		if calls != c.wantCalls || code != c.wantCode {
			t.Errorf("%q: daemon entered %d times, exit %d; want %d, %d", c.args, calls, code, c.wantCalls, c.wantCode)
		}
		if c.wantCode == exitUsage && !strings.HasSuffix(errOut.String(), usage) {
			t.Errorf("%q: stderr %q does not end with the usage", c.args, errOut.String())
		}
	}
}

// B-R01, B-R26: the help text names the options.
func TestHelpNamesDaemon(t *testing.T) {
	if !strings.Contains(usage, "\n  --daemon ") || !strings.HasPrefix(usage, "Usage: nmbd --help | --version | --daemon | --status [--json] | --results\n") {
		t.Fatalf("usage does not list --daemon:\n%s", usage)
	}
	if !strings.Contains(usage, "\n  --status ") || !strings.Contains(usage, "\n  --json ") {
		t.Fatalf("usage does not list --status and --json:\n%s", usage)
	}
}

// B-R24: --status is an option that takes --json and nothing else. With it the profile's status
// function is called once, with whether --json was given, and its code is the exit code (0 and
// 1 are the function's; 2 is the usage error of every other use). --json without --status is
// a usage error, and the daemon function is never entered.
func TestStatusOptionOnTheLine(t *testing.T) {
	const statusCode = 1
	cases := []struct {
		args      []string
		wantCalls int
		wantJSON  bool
		wantCode  int
	}{
		{[]string{"--status"}, 1, false, statusCode},
		{[]string{"-status"}, 1, false, statusCode},
		{[]string{"--status", "--json"}, 1, true, statusCode},
		{[]string{"--json", "--status"}, 1, true, statusCode},
		{[]string{"--status", "--json=false"}, 1, false, statusCode},
		{[]string{"--json"}, 0, false, exitUsage},
		{[]string{"--json", "--help"}, 0, false, exitUsage},
		{[]string{"--json", "--version"}, 0, false, exitUsage},
		{[]string{"--status", "--help"}, 0, false, exitUsage},
		{[]string{"--status", "-h"}, 0, false, exitUsage},
		{[]string{"--status", "--version"}, 0, false, exitUsage},
		{[]string{"--status", "extra"}, 0, false, exitUsage},
		{[]string{"--status", "--bogus"}, 0, false, exitUsage},
		{[]string{"--status=maybe"}, 0, false, exitUsage},
		{[]string{"--status", "--json=maybe"}, 0, false, exitUsage},
		{[]string{"--status", "--json", "--daemon"}, 0, false, exitUsage},
	}
	for _, c := range cases {
		calls, gotJSON := 0, false
		var out, errOut bytes.Buffer
		status := func(asJSON bool, _, _ io.Writer) int { calls++; gotJSON = asJSON; return statusCode }
		daemon := func(_, _ io.Writer) int { t.Errorf("%q: the daemon was entered", c.args); return 0 }
		code := run(c.args, &out, &errOut, fakeInfo, daemon, status, noResults, noSpeed, noWebPassword, noDirect, noRTR)
		if calls != c.wantCalls || gotJSON != c.wantJSON || code != c.wantCode {
			t.Errorf("%q: status entered %d times (json %v), exit %d; want %d (json %v), %d", c.args, calls, gotJSON, code, c.wantCalls, c.wantJSON, c.wantCode)
		}
		if c.wantCode == exitUsage && (!strings.HasSuffix(errOut.String(), usage) || out.Len() != 0) {
			t.Errorf("%q: stdout %q, stderr %q; want the usage on stderr only", c.args, out.String(), errOut.String())
		}
	}
}

// F00-R09: --help prints the usage to stdout and exits 0.
func TestHelpPrintsUsageExit0(t *testing.T) {
	for _, arg := range []string{"--help", "-h", "-help"} {
		code, out, errOut := call(arg)
		if code != 0 || out != usage || errOut != "" {
			t.Errorf("%s: code %d, stdout %q, stderr %q", arg, code, out, errOut)
		}
	}
}

// F00-R14: the command reference holds exactly the --help output.
func TestHelpMatchesReference(t *testing.T) {
	doc, err := os.ReadFile(referenceFile)
	if err != nil {
		t.Fatalf("reading the reference: %v", err)
	}
	text := string(doc)
	start := strings.Index(text, helpBegin)
	end := strings.Index(text, helpEnd)
	if start < 0 || end < start {
		t.Fatalf("%s has no usage block between the markers", referenceFile)
	}
	block := text[start+len(helpBegin) : end]
	_, out, _ := call("--help")
	if block != out {
		t.Errorf("reference block differs from --help:\nreference:\n%s\n--help:\n%s", block, out)
	}
}

func TestVersionLines(t *testing.T) {
	code, out, errOut := call("--version")
	want := "version: v0.0.0-20261111000000-000000000000\nmodule: nmb\ngo: go1.27.4\nos: linux\n" +
		"arch: amd64\ncgo: not recorded\nrevision: not recorded\ncommit-time: not recorded\nmodified: not recorded\n"
	if code != 0 || out != want || errOut != "" {
		t.Errorf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestVersionWithoutBuildInfoFails(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"--version"}, &out, &errOut, func() (*debug.BuildInfo, bool) { return nil, false }, noDaemon, noStatus, noResults, noSpeed, noWebPassword, noDirect, noRTR)
	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "no build information") {
		t.Errorf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestNoArgsUsageExit2(t *testing.T) {
	code, out, errOut := call()
	if code != 2 || out != "" || !strings.HasSuffix(errOut, usage) {
		t.Errorf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestUnknownOptionExit2(t *testing.T) {
	for _, args := range [][]string{{"--bogus"}, {"--help", "extra"}, {"start"}, {"--help=maybe"}} {
		code, out, errOut := call(args...)
		if code != 2 || out != "" || !strings.HasSuffix(errOut, usage) {
			t.Errorf("%q: code %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestOutputErrorExit1(t *testing.T) {
	var errOut bytes.Buffer
	if code := run([]string{"--help"}, failingWriter{}, &errOut, fakeInfo, noDaemon, noStatus, noResults, noSpeed, noWebPassword, noDirect, noRTR); code != 1 {
		t.Errorf("code %d, want 1 (stderr %q)", code, errOut.String())
	}
}

// F00-R09 (roadmap Phase 0): --help changes nothing: HOME, TMPDIR and the working folder stay empty.
func TestHelpChangesNothing(t *testing.T) {
	home, tmp, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", tmp)
	t.Chdir(cwd)
	before := os.Environ()
	if code, _, _ := call("--help"); code != 0 {
		t.Fatalf("--help exit %d", code)
	}
	for _, dir := range []string{home, tmp, cwd} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("%s: %d entries, err %v", dir, len(entries), err)
		}
	}
	if strings.Join(os.Environ(), "\n") != strings.Join(before, "\n") {
		t.Errorf("environment changed")
	}
}

// FuzzRun: any arguments give exit 0 or 2 and never panic; output goes to one stream only.
func FuzzRun(f *testing.F) {
	for _, seed := range []string{"", "--help", "-h", "--version", "--bogus", "--help\x00x", "-version=false", "--daemon", "--daemon\x00--help", "--status", "--status\x00--json", "--json"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, joined string) {
		var args []string
		if joined != "" {
			args = strings.Split(joined, "\x00")
		}
		code, out, errOut := call(args...)
		switch code {
		case 0:
			if errOut != "" || out == "" {
				t.Fatalf("%q: exit 0 with stdout %q, stderr %q", args, out, errOut)
			}
		case 2:
			if out != "" || !strings.HasSuffix(errOut, usage) {
				t.Fatalf("%q: exit 2 with stdout %q, stderr %q", args, out, errOut)
			}
		default:
			t.Fatalf("%q: exit %d", args, code)
		}
	})
}

// noSpeed stands for a build without the speed test commands.
func noSpeed(_ bool, _, stderr io.Writer) int {
	_, _ = io.WriteString(stderr, "no speed test\n")
	return exitUsage
}

// M04A-R4, R6: --speedtest and --speedtest-cancel stand alone and reach the profile's client with
// the right mode; with any other option they are a usage error and reach nothing.
func TestSpeedTestOptionsOnTheLine(t *testing.T) {
	cases := []struct {
		args     []string
		calls    int
		cancel   bool
		wantCode int
	}{
		{[]string{"--speedtest"}, 1, false, 7},
		{[]string{"--speedtest-cancel"}, 1, true, 7},
		{[]string{"--speedtest", "--speedtest-cancel"}, 0, false, exitUsage},
		{[]string{"--speedtest", "--status"}, 0, false, exitUsage},
		{[]string{"--results", "--speedtest"}, 0, false, exitUsage},
		{[]string{"--speedtest-cancel", "--json"}, 0, false, exitUsage},
		{[]string{"--speedtest", "x"}, 0, false, exitUsage},
	}
	for _, c := range cases {
		calls, cancel := 0, false
		var out, errOut bytes.Buffer
		speed := func(cn bool, _, _ io.Writer) int { calls++; cancel = cn; return 7 }
		code := run(c.args, &out, &errOut, fakeInfo, noDaemon, noStatus, noResults, speed, noWebPassword, noDirect, noRTR)
		if calls != c.calls || code != c.wantCode || cancel != c.cancel {
			t.Errorf("%q: %d calls (cancel %v), exit %d", c.args, calls, cancel, code)
		}
	}
}

// Package M-02a (brief M02A-R20): --outages stands alone and reaches the results function with
// outages set; --results reaches it without.
func TestOutagesMode(t *testing.T) {
	cases := []struct {
		args     []string
		calls    int
		outages  bool
		wantCode int
	}{
		{[]string{"--outages"}, 1, true, 7},
		{[]string{"--results"}, 1, false, 7},
		{[]string{"--outages", "--results"}, 0, false, exitUsage},
		{[]string{"--outages", "--json"}, 0, false, exitUsage},
		{[]string{"--outages", "--status"}, 0, false, exitUsage},
		{[]string{"--outages", "--daemon"}, 0, false, exitUsage},
		{[]string{"--outages", "--help"}, 0, false, exitUsage},
		{[]string{"--outages", "--speedtest"}, 0, false, exitUsage},
		{[]string{"--outages", "x"}, 0, false, exitUsage},
		{[]string{"--outages=1"}, 1, true, 7},
		{[]string{"--outages=no"}, 0, false, exitUsage},
	}
	for _, c := range cases {
		calls, outages := 0, false
		var out, errOut bytes.Buffer
		results := func(o bool, _, _ io.Writer) int { calls++; outages = o; return 7 }
		code := run(c.args, &out, &errOut, fakeInfo, noDaemon, noStatus, results, noSpeed, noWebPassword, noDirect, noRTR)
		if calls != c.calls || code != c.wantCode || outages != c.outages {
			t.Errorf("%q: %d calls (outages %v), exit %d", c.args, calls, outages, code)
		}
	}
}

// SUPPORT: --donate prints every address of internal/donate and exits 0, alone; beside another
// option it is a usage error.
func TestDonate(t *testing.T) {
	code, out, errOut := call("--donate")
	if code != 0 || errOut != "" || !strings.Contains(usage, "\n  --donate ") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, a := range donate.Addresses() {
		if !strings.Contains(out, "  "+a.Network+": "+a.Address+"\n") {
			t.Errorf("no %s in %q", a.Key, out)
		}
	}
	for _, args := range [][]string{{"--donate", "--status"}, {"--donate", "x"}, {"--donate=x"}} {
		if code, _, _ := call(args...); code != exitUsage {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}
