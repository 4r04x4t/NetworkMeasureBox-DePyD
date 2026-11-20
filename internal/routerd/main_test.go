package routerd

import (
	"testing"

	"nmb/internal/testbed/host"
)

// TestMain gives the test binary its own HOME and TMPDIR and fails it when a test leaves
// anything there: the daemon has no fallback folder (KF-0290).
func TestMain(m *testing.M) { host.Main(m) }
