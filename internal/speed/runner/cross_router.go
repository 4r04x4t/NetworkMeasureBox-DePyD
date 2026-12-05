//go:build router

package runner

import "nmb/internal/clock"

// withCross is the general build's cross-traffic figure (package G7a); the router build keeps
// its runner as it is.
func (r *Runner) withCross(raw []byte, _ usageRun, _ clock.Mono) []byte { return raw }
