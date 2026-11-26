//go:build nmbprobe

package routerd

import "nmb/internal/sandbox"

// RunUnfiltered runs the daemon body without the proof that the seccomp filter is on. It
// exists only in a build with the tag nmbprobe, which no product build sets (tools/router/
// build.sh builds nmbd with -tags router and checks the recorded tags): it is the body of
// tools/router/daemonprobe, the workload of router:seccomp-trace, because under
// qemu-mips-static the filter cannot be installed and Run refuses. state is written into the
// sandbox_state line as it is, so the probe's lines say what it ran under.
func RunUnfiltered(state sandbox.State, d Deps) int {
	d.sandbox = state.String()
	return runBody(d)
}

// StatusUnfiltered runs the status client without the proof, for the same helper and the same
// reason: the client's system calls belong in the trace too.
func StatusUnfiltered(d StatusDeps) int { return statusBody(d) }

// ResultsUnfiltered runs the results client without the proof, for the same helper (SPD-1 round
// 2, F8: the speed foundation's calls belong in the trace too).
func ResultsUnfiltered(d ResultsDeps) int { return resultsBody(d) }

// SpeedTestUnfiltered runs the speed test client without the proof, for the same helper
// (package M-04a: a person's run and its engine's calls belong in the trace too).
func SpeedTestUnfiltered(d SpeedDepsCLI) int { return speedBody(d) }
