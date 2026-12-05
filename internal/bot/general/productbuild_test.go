//go:build !router

package general

import (
	"testing"

	"nmb/internal/testbed/tier"
)

// needProductBuild ends a seccomp test as not run when the test binary is not built the way
// nmb-bot is (CGO_ENABLED=0, no race detector): the race detector's runtime makes calls of its
// own, and under cgo every new thread is a glibc pthread that registers rseq, which the general
// filter refuses. Neither is a call nmb-bot makes, so the child would test the build.
func needProductBuild(t *testing.T) {
	t.Helper()
	switch {
	case raceOn:
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "race detector: its own system calls are not nmb-bot's")
	case cgoOn:
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "cgo: glibc threads register rseq; nmb-bot is built with CGO_ENABLED=0")
	}
}
