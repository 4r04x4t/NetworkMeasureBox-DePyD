package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// noWebPassword stands for a build without the web password commands.
func noWebPassword(_ bool, _, stderr io.Writer) int {
	_, _ = io.WriteString(stderr, "no web password\n")
	return exitUsage
}

// S-01r R1: --web-password and --web-password-clear stand alone and reach the profile with
// the right mode; with any other option they are a usage error and reach nothing.
func TestWebPasswordOptionsOnTheLine(t *testing.T) {
	for _, c := range []struct {
		args  []string
		calls int
		clear bool
	}{
		{[]string{"--web-password"}, 1, false},
		{[]string{"--web-password-clear"}, 1, true},
		{[]string{"--web-password", "--status"}, 0, false},
		{[]string{"--web-password-clear", "--daemon"}, 0, false},
	} {
		var out, errOut bytes.Buffer
		calls, clear := 0, false
		code := run(c.args, &out, &errOut, fakeInfo, noDaemon, noStatus, noResults, noSpeed, func(cl bool, _, _ io.Writer) int { calls++; clear = cl; return exitOK }, noDirect, noRTR)
		if calls != c.calls || clear != c.clear || (c.calls == 0) != (code == exitUsage) {
			t.Errorf("%v: %d calls, clear %v, code %d", c.args, calls, clear, code)
		}
	}
}

// TestPasswordArgvRefused (S-01r R1): a value on the command line is refused and never echoed,
// whatever form it takes.
func TestPasswordArgvRefused(t *testing.T) {
	const secret = "Hunter2-typed-by-mistake"
	for _, args := range [][]string{
		{"--web-password=" + secret},
		{"-web-password=" + secret},
		{"--web-password", secret},
		{secret, "--web-password"},
		{"--web-password-clear=" + secret},
	} {
		var out, errOut bytes.Buffer
		calls := 0
		code := run(args, &out, &errOut, fakeInfo, noDaemon, noStatus, noResults, noSpeed, func(bool, io.Writer, io.Writer) int { calls++; return exitOK }, noDirect, noRTR)
		if code != exitUsage || calls != 0 || strings.Contains(out.String()+errOut.String(), secret) {
			t.Errorf("%v: code %d, calls %d, output %q", args, code, calls, errOut.String())
		}
	}
}
