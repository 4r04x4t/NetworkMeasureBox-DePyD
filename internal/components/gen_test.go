//go:build !router

package components

import (
	"os"
	"testing"

	"nmb/internal/testbed/tier"
)

// TestWriteTSV regenerates the installer's copy: NMB_WRITE_TSV=1 go test -run TestWriteTSV.
func TestWriteTSV(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_WRITE_TSV")                                                                     // NMB_TESTBED_TIERS=harness NMB_WRITE_TSV=1 go test -run TestWriteTSV
	if err := os.WriteFile("../../packaging/install/components.tsv", []byte(TSV()), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}
