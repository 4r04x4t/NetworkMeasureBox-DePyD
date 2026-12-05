//go:build nmbprobe && !router

package main

import (
	"io"

	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/speed/general"
)

// hasBody: this build can run the daemon body.
const hasBody = true

// runBody runs the daemon body without the proof of the filter: the one thing this helper is
// for, and the reason it is never packaged.
func runBody(state sandbox.State, d routerd.Deps) int {
	return routerd.RunUnfiltered(state, d)
}

// runStatus runs the status client without the proof of the filter, for the same reason.
func runStatus(d routerd.StatusDeps) int { return routerd.StatusUnfiltered(d) }

// runResults runs the results client without the proof of the filter.
func runResults(d routerd.ResultsDeps) int { return routerd.ResultsUnfiltered(d) }

// runSpeedTest runs the speed test client without the proof of the filter.
func runSpeedTest(d routerd.SpeedDepsCLI) int { return routerd.SpeedTestUnfiltered(d) }

// runDirect is nmbd --speedtest-direct's run (general.Main) without the proof of the filter.
func runDirect(stdout, stderr io.Writer) int { return general.Main(stdout, stderr) }
