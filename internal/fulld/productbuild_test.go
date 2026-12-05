//go:build !router

package fulld

import (
	"testing"

	"nmb/internal/testbed/tier"
)

// needProductBuild ends a seccomp test as not run when the test binary is not built the way nmbd
// is (CGO_ENABLED=0, no race detector). The race detector's runtime makes calls of its own; under
// cgo every new thread is a glibc pthread that registers rseq, which the general filter refuses
// (EPERM), and glibc then aborts ("Fatal glibc error: rseq registration failed"). Neither is a
// call nmbd makes, so the child would test the build, not the product.
func needProductBuild(t *testing.T) {
	t.Helper()
	switch {
	case raceOn:
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "race detector: its own system calls are not nmbd's")
	case cgoOn:
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonNotProductBuild, "cgo: glibc threads register rseq; nmbd is built with CGO_ENABLED=0")
	}
}
