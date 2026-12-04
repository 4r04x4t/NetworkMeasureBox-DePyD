//go:build !router

package ooklasvc

import (
	"context"
	"os"
	"path/filepath"
	"net/netip"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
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

// TestHarnessFailover (OOKLA-FAILOVER): the engine's failover with the real program under the
// unit's sandbox: a server id Ookla does not know (1) is followed by the fallback (2, also
// unknown); both fail on Ookla's side before any test, so no measurement is made.
func TestHarnessFailover(t *testing.T) {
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
	var asked []uint32
	var rep ookla.Report
	acc := ookla.Acceptance{PersonalUse: true, Licence: true, Privacy: true, At: time.Unix(1, 0).UTC(), Version: in.Version,
		Archive: in.Archive, SummaryVersion: 1}
	e, err := ookla.New(ookla.Deps{Install: in, Acceptance: acc, ServerID: 1, Fallback: []uint32{2},
		Addrs:  func(string) ([]netip.Addr, error) { return nil, nil },
		Report: func(r ookla.Report) { rep = r },
		Exec: func(ctx context.Context, iface string, id uint32) ookla.Output {
			asked = append(asked, id)
			return l.Run(ctx, iface, id)
		}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Run(context.Background(), speed.Request{Clock: nmbclock.New(nil, nil), Budget: speed.Budget{Decided: true, Unlimited: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || asked[0] != 1 || asked[1] != 2 || res.Reason != ookla.ReasonServerNotFound || len(rep.Tries) != 2 {
		t.Fatalf("asked %v reason %q tries %+v", asked, res.Reason, rep.Tries)
	}
	if from, why, _, ok := ookla.FallbackOf(res.RawJSON); !ok || from != 1 || why != ookla.ClassServerNotFound {
		t.Fatalf("record %s", res.RawJSON)
	}
	t.Logf("tries %+v, reason %s", rep.Tries, res.Reason)
}
