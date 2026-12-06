//go:build router

package routerd

import (
	"nmb/internal/speed/runner"
	"nmb/internal/status"
)

// The router's side of the engine set (package M-04c, brief M-04c R13): one engine.

// hasEngine: the router's runner needs its engine.
func (rd RunDeps) hasEngine() bool { return rd.Engine != nil || rd.General.HTTP != nil }

// engineDetails: the router's record has no engine set members.
func engineDetails(runner.Status) []status.Member { return nil }
