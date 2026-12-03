package rtnl_test

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform"
	"nmb/platform/linux/rtnl"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 20 * time.Second

func wan(n int) netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, n) }

func wan24(n int) netip.Prefix { return netip.PrefixFrom(wan(n), 24) }

// bed is node a with cable v0 to z (192.0.2.1/24 and .2), a default route via .2 added by the
// test bed (a foreign route), and the backend opened in a.
func bed(t *testing.T, b *netns.Bed) (*netns.Node, *rtnl.Backend) {
	t.Helper()
	a, z := b.Node("a"), b.Node("z")
	b.Cable(a, "v0", z, "v1")
	b.Addr(a, "v0", wan24(1))
	b.Addr(z, "v1", wan24(2))
	b.Route(a, netip.MustParsePrefix("0.0.0.0/0"), wan(2))
	var be *rtnl.Backend
	if err := a.Do(func() (err error) { be, err = rtnl.Open(); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	return a, be
}

// T-N01-01, REQ-RM-0021, REQ-RM-1414: links, addresses and routes read by rtnl equal the test
// bed's view.
func TestRtnlReads(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be := bed(t, b)
		ctx := tier.RealDeadline(t, hangLimit)
		links, err := be.Links(ctx)
		if err != nil || len(links) != len(a.Links()) {
			t.Fatalf("links %+v %v", links, err)
		}
		v0 := a.Link("v0")
		snap, err := be.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ip, ok := snap.UsableAddr(v0.Index, 4); !ok || ip != wan(1) {
			t.Errorf("usable address of v0: %v %v", ip, ok)
		}
		def := findDefault(snap.Routes)
		if def == nil || def.Gateway != wan(2) || def.Link != v0.Index || def.Owned() {
			t.Errorf("default route %+v", def)
		}
		if l := snap.Links[v0.Index]; l.Name != "v0" || !l.HasStats || l.Kind != "veth" || !l.AdminUp() {
			t.Errorf("v0 %+v", l)
		}
	})
}

func readSnap(t *testing.T, ctx context.Context, be *rtnl.Backend) rtnl.Checkpoint {
	t.Helper()
	cp, err := be.Checkpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return cp
}

func findDefault(rs []rtnl.Route) *rtnl.Route {
	for i := range rs {
		if rs[i].Default() && rs[i].Family == 2 {
			return &rs[i]
		}
	}
	return nil
}

// T-N01-06, T-N01-16, F04d-R07, F04d-R18: NMB's route, rule and address carry protocol 229; a
// delete by NMB's selector never removes the foreign default route; a rollback removes exactly
// what NMB added since the checkpoint.
func TestRtnlOwnedWritesAndRollback(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be := bed(t, b)
		ctx := tier.RealDeadline(t, hangLimit)
		idx := a.Link("v0").Index
		cp := readSnap(t, ctx, be)
		if len(cp.Routes)+len(cp.Rules)+len(cp.Addrs) != 0 {
			t.Fatalf("NMB objects before any write: %+v", cp)
		}
		foreign := rtnl.Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: wan(2), Link: idx}
		if err := be.RouteDelete(ctx, foreign, false); !isCode(err, "not_found") {
			t.Errorf("deleting the foreign default by NMB's selector: %v", err)
		}
		write(t, ctx, be, idx)
		now := readSnap(t, ctx, be)
		if len(now.Routes) != 1 || now.Routes[0].Metric != 50 || len(now.Rules) != 1 || len(now.Addrs) != 1 {
			t.Fatalf("NMB objects after the writes: %+v", now)
		}
		if err := be.Rollback(ctx, cp); err != nil {
			t.Fatal(err)
		}
		after := readSnap(t, ctx, be)
		if len(after.Routes)+len(after.Rules)+len(after.Addrs) != 0 {
			t.Errorf("left after rollback: %+v", after)
		}
		snap, _ := be.Routes(ctx, 2, rtnl.TableMain)
		if findDefault(snap) == nil {
			t.Error("the foreign default route was removed")
		}
	})
}

func write(t *testing.T, ctx context.Context, be *rtnl.Backend, idx int32) {
	t.Helper()
	r := rtnl.Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: wan(2), Link: idx, Metric: 50}
	if err := be.RouteReplace(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := be.RouteReplace(ctx, r); err != nil { // idempotent: still one route
		t.Fatal(err)
	}
	rule := rtnl.Rule{Family: 2, Priority: 1000, From: wan24(1).Masked(), Table: 150}
	if err := be.RuleAdd(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err := be.AddrAdd(ctx, idx, wan24(9)); err != nil {
		t.Fatal(err)
	}
}

func isCode(err error, code string) bool {
	pe, ok := err.(*platform.Error)
	return ok && pe.Code == code
}

// T-N01-02, REQ-RM-0021, F04d-R08: the watcher's snapshot follows an address added and a link
// set down (its routes read again) from events alone.
func TestRtnlWatcher(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be := bed(t, b)
		var w *rtnl.Watcher
		if err := a.Do(func() (err error) { w, err = rtnl.NewWatcher(be); return err }); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(tier.RealDeadline(t, hangLimit))
		done := make(chan error, 1)
		notices := w.Notices()
		go func() { done <- w.Run(ctx) }()
		idx := a.Link("v0").Index
		waitFor(t, ctx, w, notices, func(s *rtnl.Snapshot) bool { return findDefault(s.Routes) != nil })
		b.Addr(a, "v0", wan24(7))
		waitFor(t, ctx, w, notices, func(s *rtnl.Snapshot) bool {
			return slices.ContainsFunc(s.Addrs, func(x rtnl.Addr) bool { return x.Prefix == wan24(7) })
		})
		if err := be.LinkSetUp(ctx, idx, false); err != nil {
			t.Fatal(err)
		}
		waitFor(t, ctx, w, notices, func(s *rtnl.Snapshot) bool {
			return !s.Links[idx].AdminUp() && findDefault(s.Routes) == nil
		})
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func waitFor(t *testing.T, ctx context.Context, w *rtnl.Watcher, n <-chan struct{}, ok func(*rtnl.Snapshot) bool) {
	t.Helper()
	for {
		if s := w.Current(); s != nil && ok(s) {
			return
		}
		select {
		case <-n:
		case <-ctx.Done():
			t.Fatal("the snapshot never showed the change")
		}
	}
}
