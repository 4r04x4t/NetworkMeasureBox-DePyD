package netns_test

import (
	"testing"

	"nmb/internal/testbed/host"
)

// TestMain is exactly host.Main(m): in run N it runs in the host's namespaces before any bed
// exists, so it may do nothing else (brief F-06 5.4.1 (e), hermeticcheck rule netnsmain).
func TestMain(m *testing.M) { host.Main(m) }
