//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotCap(t *testing.T) {
	if string(capText("short")) != "short" {
		t.Fatal("short text changed")
	}
	b := capText(strings.Repeat("x", SnapshotMax*2))
	if len(b) != SnapshotMax || !strings.HasSuffix(string(b), snapshotCut) {
		t.Fatalf("cap: %d bytes", len(b))
	}
	p := filepath.Join(t.TempDir(), SnapshotName)
	if err := writeCapped(p, b); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != stateFileMode || fi.Size() != SnapshotMax {
		t.Fatal(fi, err)
	}
	if SnapshotName != "debug-snapshot.md" || SnapshotMax != 256<<10 {
		t.Fatal("the name and limit must match internal/maint (SnapshotSrc, SnapshotMax)")
	}
}
