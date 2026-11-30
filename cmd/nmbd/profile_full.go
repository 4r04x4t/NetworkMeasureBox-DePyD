//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes): the Go runtime defaults stay as they are.

import (
	"errors"
	"io"

	"nmb/internal/sandbox"
	"nmb/internal/speed/general"
)

const profileName = "full"

// sandboxMode: the filter stays off outside the router build until Q-A3-1 is answered.
const sandboxMode = sandbox.Off

func applyProfile(func(string) string, func(int) int, func(int64) int64, func(int) int, func(string) error, io.Writer) {
}

// startDaemon: the full build has no router daemon; its daemon is P-10's, and its sandbox is not
// this filter (RT-1043a3 A3-R11). --daemon is a usage error here (brief RT-1043b 3.1 point 3).
func startDaemon(_ sandbox.Outcome, _, stderr io.Writer) int {
	return usageError(stderr, errors.New("--daemon is not available in this build"))
}

// startStatus: no router daemon, so nothing to ask (brief RT-1043b 3.5). A usage error, as --daemon.
func startStatus(_ sandbox.Outcome, _ bool, _, stderr io.Writer) int {
	return usageError(stderr, errors.New("--status is not available in this build"))
}

// startResults: no router daemon, so no rows to ask for (package SPD-1). A usage error, as --daemon.
func startResults(_ sandbox.Outcome, outages bool, _, stderr io.Writer) int {
	name := "--results"
	if outages {
		name = "--outages"
	}
	return usageError(stderr, errors.New(name+" is not available in this build"))
}

// startSpeedTest: no daemon to ask, so --speedtest runs one speed test in the foreground with
// this build's engines (LibreSpeed, package M-17) and prints one JSON line per engine; there is
// no running test to cancel, so --speedtest-cancel is a usage error, as --daemon.
func startSpeedTest(_ sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int {
	if cancel {
		return usageError(stderr, errors.New("--speedtest-cancel is not available in this build"))
	}
	run := general.Main
	if speedTestMain != nil {
		run = speedTestMain
	}
	return run(stdout, stderr)
}

// speedTestMain is nil in the product, so --speedtest runs general.Main; only the test sets it,
// to put fake engines behind --speedtest (no network in tests). No initialiser: package
// initialisation refers to nothing (F-06 hermeticcheck), and no product file assigns it
// (daemon_source_test.go).
var speedTestMain func(stdout, stderr io.Writer) int

// startWebPassword: no router daemon and no web page of it (package S-01r). A usage error, as
// --daemon.
func startWebPassword(_ sandbox.Outcome, clear bool, _, stderr io.Writer) int {
	name := "--web-password"
	if clear {
		name = "--web-password-clear"
	}
	return usageError(stderr, errors.New(name+" is not available in this build"))
}
