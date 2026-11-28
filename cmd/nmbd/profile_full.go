//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes): the Go runtime defaults stay as they are.

import (
	"errors"
	"io"

	"nmb/internal/sandbox"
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

// startSpeedTest: no router daemon, so no speed test to ask for (package M-04a). A usage error,
// as --daemon.
func startSpeedTest(_ sandbox.Outcome, cancel bool, _, stderr io.Writer) int {
	name := "--speedtest"
	if cancel {
		name = "--speedtest-cancel"
	}
	return usageError(stderr, errors.New(name+" is not available in this build"))
}

// startWebPassword: no router daemon and no web page of it (package S-01r). A usage error, as
// --daemon.
func startWebPassword(_ sandbox.Outcome, clear bool, _, stderr io.Writer) int {
	name := "--web-password"
	if clear {
		name = "--web-password-clear"
	}
	return usageError(stderr, errors.New(name+" is not available in this build"))
}
