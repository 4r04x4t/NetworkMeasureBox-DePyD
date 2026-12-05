//go:build !router

package components

import (
	"os"
	"testing"
)

// TestWriteTSV regenerates the installer's copy: NMB_WRITE_TSV=1 go test -run TestWriteTSV.
func TestWriteTSV(t *testing.T) {
	if os.Getenv("NMB_WRITE_TSV") != "1" {
		t.Skip("set NMB_WRITE_TSV=1 to regenerate packaging/install/components.tsv")
	}
	if err := os.WriteFile("../../packaging/install/components.tsv", []byte(TSV()), 0o644); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
}
