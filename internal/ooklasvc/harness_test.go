//go:build !router

package ooklasvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed/ookla"
)

// TestHarnessServerList is tools/ookla-harness.sh's run (AUTO follow-up): the installed, pinned
// program's server list under nmb-ookla.service's own sandbox (user nmb-ookla, the unit's
// [Service] settings), in a private home; skipped unless NMB_OOKLA_HARNESS=1.
func TestHarnessServerList(t *testing.T) {
	if os.Getenv("NMB_OOKLA_HARNESS") != "1" {
		t.Skip("tools/ookla-harness.sh runs this under the unit's sandbox")
	}
	in, err := LoadInstall(Base)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	l, err := ookla.NewLocal(in, home, filepath.Join(home, "tmp"), nmbclock.New(nil, nil), func(c string) { t.Log(c) })
	if err != nil {
		t.Fatal(err)
	}
	out := l.Servers(context.Background())
	list, err := ookla.ParseServers(out.Stdout)
	if out.Exit != 0 || err != nil || len(list) == 0 {
		t.Fatalf("exit %d err %v stderr %.200s", out.Exit, err, out.Stderr)
	}
	t.Logf("%d servers, nearest #%d %s (%s, %s)", len(list), list[0].ID, list[0].Sponsor, list[0].Location, list[0].Country)
}
