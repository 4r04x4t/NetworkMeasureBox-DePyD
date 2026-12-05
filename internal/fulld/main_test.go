//go:build !router

package fulld

import (
	"testing"

	"nmb/internal/testbed/host"
)

// TestMain gives the test binary its own HOME, TMPDIR and GOTMPDIR and fails it when a test
// leaves anything there (brief F-06 5.2.2 point 1, KF-0290).
func TestMain(m *testing.M) { host.Main(m) }
