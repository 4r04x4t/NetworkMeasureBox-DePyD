//go:build !router

package main

import (
	"flag"
	"io"
	"os"

	"nmb/internal/fulld"
)

// The system modes (package P-10a-1, fix round 2, findings F1 and F2-trace-root-passwd-path):
// without --root, the helper takes exactly one of nmbd's own commands and runs it as nmbd of
// the full build does, on the product's places of fulld.System():
//
//	fullprobe --status [--json] | --outages | --results | --speedtest | --speedtest-cancel
//	        | --speedtest-direct | --web-password | --web-password-clear
//
// Started by root, fulld.System reads /etc/passwd whole and looks at /var/lib/nmbd and
// /run/nmbd; --speedtest-direct is M-17's foreground LibreSpeed run (general.Main). Under QEMU
// user mode the shipped nmbd refuses every one of these (no filter can be installed there), so
// this is how the trace of the allow lists sees what they call. On a real kernel the filter is
// on, as in nmbd. Only the proof is skipped (body_probe.go), never the places or the calls.

// The system modes by their flag names; each stands alone (--json only beside --status).
const (
	modeStatus      = "status"
	modeOutages     = "outages"
	modeResults     = "results"
	modeSpeed       = "speedtest"
	modeSpeedCancel = "speedtest-cancel"
	modeSpeedDirect = "speedtest-direct"
	modeWeb         = "web-password"
	modeWebClear    = "web-password-clear"
)

// systemModes are the flags of the system modes, in the order of nmbd's usage.
func systemModes() []string {
	return []string{modeStatus, modeOutages, modeResults, modeSpeed, modeSpeedCancel, modeSpeedDirect, modeWeb, modeWebClear}
}

// parseSystem reads a command line without --root: one system mode, and --json only with
// --status. ok false is a usage error.
func parseSystem(args []string) (mode string, asJSON, ok bool) {
	fs := flag.NewFlagSet("fullprobe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	modes := systemModes()
	set := make(map[string]*bool, len(modes))
	for _, m := range modes {
		set[m] = fs.Bool(m, false, "nmbd --"+m+" on the product's places")
	}
	js := fs.Bool("json", false, "with --status: one JSON object")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		return "", false, false
	}
	for _, m := range modes {
		if !*set[m] {
			continue
		}
		if mode != "" {
			return "", false, false
		}
		mode = m
	}
	if mode == "" || *js && mode != modeStatus {
		return "", false, false
	}
	return mode, *js, true
}

// runSystem runs one system mode on p (fulld.System() in the program) as nmbd does.
func runSystem(mode string, asJSON bool, p fulld.Places, in *os.File, stdout, stderr io.Writer) int {
	switch mode {
	case modeStatus:
		return runStatus(fulld.StatusDeps(p, asJSON, stdout, stderr))
	case modeOutages, modeResults:
		return runResults(fulld.ResultsDeps(p, mode == modeOutages, stdout, stderr))
	case modeSpeed, modeSpeedCancel:
		return runSpeedTest(fulld.SpeedTestDeps(p, mode == modeSpeedCancel, stdout, stderr))
	case modeSpeedDirect:
		return runDirect(stdout, stderr)
	case modeWeb, modeWebClear:
		return webPassword(p, mode == modeWebClear, in, stdout, stderr)
	}
	return exitUsage
}
