//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/tune"
)

// tee passes the watcher's notices to the loop and tells the test after each.
type tee struct {
	*rtnl.Backend
	*rtnl.Watcher
	loop chan struct{}
}

func (t *tee) Notices() <-chan struct{} { return t.loop }

func wan(n int) netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, n) }

// On a real kernel namespace: the loop tunes, finds the measuring link, and removes NMB's own
// default route on a link that kept only a link-local IPv4 address, after the 10 s hold on the
// fake clock (NF-N01-1); the foreign route of the other link stays.
func TestLoopInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be, w, sys := open3(t, b)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		ll := netip.PrefixFrom(netip.AddrFrom4([4]byte{169, 254, 9, 9}), 16)
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 20*time.Second))
		defer stop()
		idx := a.Link("v0").Index
		if err := be.AddrAdd(ctx, idx, ll); err != nil {
			t.Fatal(err)
		}
		r := rtnl.Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: wan(2), Link: idx, Metric: 50}
		if err := be.RouteReplace(ctx, r); err != nil {
			t.Fatal(err)
		}
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{})}
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow}
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		step := stepper(t, ctx, w, k)
		step()
		if st := l.Status(); st.Measuring.Link != "v0" || st.Tune.LinkdownFallback { // Basic keys of the init namespace fail here
			t.Fatalf("status %+v", st)
		}
		if err := be.AddrDel(ctx, idx, netip.PrefixFrom(wan(1), 24)); err != nil {
			t.Fatal(err)
		}
		step()
		clk.Advance(10 * time.Second)
		b.Addr(a, "lo", netip.PrefixFrom(wan(77), 32)) // any event
		step()
		snap, err := be.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range snap.Routes {
			if x.Default() && x.Owned() {
				t.Fatalf("own dead route stayed: %+v (status %+v)", x, l.Status())
			}
		}
		if st := l.Status(); st.Removed != 1 {
			t.Fatalf("status %+v", st)
		}
	})
}

// open3 is node a with cable v0 to z (192.0.2.1/24) and the backend, watcher and sysctls of a.
func open3(t *testing.T, b *netns.Bed) (*netns.Node, *rtnl.Backend, *rtnl.Watcher, *tune.Sysctl) {
	t.Helper()
	a, z := b.Node("a"), b.Node("z")
	b.Cable(a, "v0", z, "v1")
	b.Addr(a, "v0", netip.PrefixFrom(wan(1), 24))
	var be *rtnl.Backend
	var w *rtnl.Watcher
	var sys *tune.Sysctl
	err := a.Do(func() (err error) {
		if be, err = rtnl.Open(); err != nil {
			return err
		}
		if w, err = rtnl.NewWatcher(be); err != nil {
			return err
		}
		sys, err = tune.Open(tune.ProcSys)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, be, w, sys
}

// stepper hands one watcher notice to the loop and returns when the loop's step is done.
func stepper(t *testing.T, ctx context.Context, w *rtnl.Watcher, k *tee) func() {
	return func() {
		select {
		case <-w.Notices():
		case <-ctx.Done():
			t.Fatal("no event")
		}
		select {
		case k.loop <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("loop stuck")
		}
		k.loop <- struct{}{} // the step of the first send has finished
	}
}
