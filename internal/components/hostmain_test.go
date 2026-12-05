//go:build !router

package components

import (
	"testing"

	"nmb/internal/testbed/host"
)

// TestMain runs the package's tests in the test bed's clean environment (host.Main).
func TestMain(m *testing.M) { host.Main(m) }
