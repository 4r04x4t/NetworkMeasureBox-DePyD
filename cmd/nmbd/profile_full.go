//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes; package P-10a): the Go runtime defaults stay as they
// are, and --daemon, --status, --results, --outages and --web-password are the same daemon body
// and clients as the router's (package routerd), given the full profile's places and parts by
// internal/fulld.

import (
	"errors"
	"fmt"
	"io"
	"os"

	"nmb/internal/clock"
	"nmb/internal/fulld"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/speed/general"
	"nmb/internal/web/login"
)

const profileName = fulld.ProfileName

// sandboxMode: the general build asks for its seccomp filter, as the router build does (package
// P-10a-1; owner decision of 2026-12-02, which reverses the answer to Q-A3-1 of 2026-11-19 and
// decides brief P-10a B1, question Q1). internal/sandbox has the allow lists of linux/amd64,
// linux/arm64 and linux/arm. The daemon body is entered only with the proof of an installed
// filter (routerd.Run): where the kernel cannot install it (no seccomp, or another
// architecture) --daemon and the clients below refuse with one line and exit code 1. Nothing
// here leads around that.
const sandboxMode = sandbox.On

func applyProfile(func(string) string, func(int) int, func(int64) int64, func(int) int, func(string) error, io.Writer) {
}

// startDaemon is --daemon of the full build: the same three statements as the router's.
// sandbox.Require is called before anything is opened, read or written; any state but Installed
// is one line on stderr and exit code 1. The places and the daemon's parts are looked up behind
// the proof only (they are arguments of routerd.Run).
func startDaemon(state sandbox.Outcome, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Run(proof, fulld.WithSignals(fulld.Deps(fulld.System(), stdout, stderr)))
}

// startStatus is --status of the full build: the same three statements.
func startStatus(state sandbox.Outcome, asJSON bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Status(proof, fulld.StatusDeps(fulld.System(), asJSON, stdout, stderr))
}

// startResults is --results and --outages of the full build: the same three statements.
func startResults(state sandbox.Outcome, outages bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Results(proof, fulld.ResultsDeps(fulld.System(), outages, stdout, stderr))
}

// startSpeedTest: --speedtest runs one speed test in the foreground with this build's engines
// (LibreSpeed, package M-17) and prints one JSON line per engine. The run is general.Main,
// passed as an argument: cmd/nmbd keeps no package-level hook another package could swap by a
// linkname directive, and the test hands speedTest its fake run instead. The daemon's own
// client of a person's test (routerd.SpeedTest, as on the router) is not wired here: brief
// P-10a names it, M-17 was accepted with this foreground run after the brief was written, and
// which of the two --speedtest is in the full build is the integrator's decision.
func startSpeedTest(_ sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int {
	return speedTest(general.Main, cancel, stdout, stderr)
}

// speedTest is --speedtest with the run given; the foreground run has no running test to
// cancel, so --speedtest-cancel is a usage error.
func speedTest(run func(stdout, stderr io.Writer) int, cancel bool, stdout, stderr io.Writer) int {
	if cancel {
		return usageError(stderr, errors.New("--speedtest-cancel is not available in this build"))
	}
	return run(stdout, stderr)
}

// startWebPassword is --web-password and --web-password-clear of the full build (package
// S-01r): the same Require and refusal, then the login's client on standard input.
func startWebPassword(state sandbox.Outcome, clear bool, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return setWebPassword(fulld.System(), clear, stdout, stderr)
}

// reasonNoDaemonUser: the daemon's user and group are not known (the service never started, so
// its state folder is missing): the login file's group cannot be set.
const reasonNoDaemonUser = "no_daemon_user"

// setWebPassword is the client of internal/web/login on standard input, reached behind the
// filter only (startWebPassword). It prints "web-login: set" (or "cleared") or a refusal code,
// never a byte of the password.
func setWebPassword(p fulld.Places, clear bool, stdout, stderr io.Writer) int {
	d := fulld.WebPassword(p, os.Stdin)
	reason, done := reasonNoDaemonUser, "set"
	switch {
	case clear:
		reason, done = login.Clear(d), "cleared"
	case p.Known:
		reason = login.Set(d)
	}
	if reason != "" {
		_, _ = fmt.Fprintf(stderr, "web-login: refused: %s\n", reason)
		return exitFailure
	}
	return write(stdout, stderr, "web-login: "+done+"\n")
}
