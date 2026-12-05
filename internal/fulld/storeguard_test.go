//go:build !router

package fulld

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// GAPS-4 item 3: the guard takes only the old minute files and outage lists of the state folder,
// oldest first, never the file still being written nor any other file.
func TestGuardFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	put := func(name string, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	put("pm-20261203T10.txt", 50*time.Hour)
	put("outages-2026-11.txt", 300*time.Hour)
	put("pm-20261205T11.txt", time.Hour) // being written
	put("results.0.jsonl", 400*time.Hour)
	put("box_uid", 400*time.Hour)
	if err := os.Symlink(filepath.Join(dir, "box_uid"), filepath.Join(dir, "pm-link.txt")); err != nil {
		t.Fatal(err)
	}
	got := oldStateFiles(dir, now)
	if !slices.Equal(got, []string{"outages-2026-11.txt", "pm-20261203T10.txt"}) {
		t.Fatalf("%v", got)
	}
}

func TestGuardSettings(t *testing.T) {
	if k, m, on := guardSettings(map[string]string{}); k != 7 || m != 0 || !on {
		t.Fatalf("defaults %d %d %v", k, m, on)
	}
	k, m, on := guardSettings(map[string]string{"storage.keep_days": "30", "storage.min_free_mb": "500", "storage.auto_cleanup": "false"})
	if k != 30 || m != 500 || on {
		t.Fatalf("set %d %d %v", k, m, on)
	}
	if k, m, _ := guardSettings(map[string]string{"storage.keep_days": "0", "storage.min_free_mb": "-1"}); k != 7 || m != 0 {
		t.Fatalf("out of range taken: %d %d", k, m)
	}
}
