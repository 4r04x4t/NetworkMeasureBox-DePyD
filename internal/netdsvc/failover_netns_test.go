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
	"nmb/netd/link"
	"nmb/netd/uplink"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/tune"
)

// G5b on a real kernel namespace, never on the host's links: box a has the primary WAN v0 to
// isp1 and the backup w0 to isp2; both ISPs answer the detection target. With isp1's cable
// pulled, 3 failed checks put NMB's failover default route (metric 10, via isp2) in the kernel;
// with the cable back, 3 good checks remove it. The checks are real echo sockets bound to each
// link; only the loop's time is the fake clock.
func TestFailoverInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, isp1, isp2 := b.Node("a"), b.Node("isp1"), b.Node("isp2")
		c1 := b.Cable(a, "v0", isp1, "i0")
		b.Cable(a, "w0", isp2, "j0")
		gw1, gw2 := wan(1), reserved.IPv4(reserved.BlockISP, 1)
		target := reserved.IPv4(reserved.BlockInternet, 9)
		b.Addr(isp1, "i0", netip.PrefixFrom(gw1, 24))
		b.Addr(isp2, "j0", netip.PrefixFrom(gw2, 24))
		b.Addr(isp1, "lo", netip.PrefixFrom(target, 32))
		b.Addr(isp2, "lo", netip.PrefixFrom(target, 32))
		b.Addr(a, "v0", netip.PrefixFrom(wan(2), 24))
		b.Addr(a, "w0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
		def := netip.MustParsePrefix("0.0.0.0/0")
		b.RouteMetric(a, def, gw1, 100)
		b.RouteMetric(a, def, gw2, 200)
		b.Route(isp1, def, wan(2))
		b.Route(isp2, def, reserved.IPv4(reserved.BlockISP, 2))
		be, w, sys := boxKernel(t, a)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 90*time.Second))
		defer stop()
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{}, 64)}
		cfg := uplink.Config{Primary: "v0", Backup: "w0", Mode: uplink.ModeFailover, Timeout: 15 * time.Second,
			Targets: []netip.Addr{target}}
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow,
			Uplinks: func() (uplink.Config, error) { return cfg, nil },
			Echo: func(ln string, tg netip.Addr, wait time.Duration) error {
				var e error
				_ = a.Do(func() error { e = uplink.Check(ln, tg, wait); return nil })
				return e
			}}
		go func() { _ = w.Run(ctx) }()
		go func() { // pass every kernel event on
			for {
				select {
				case <-w.Notices():
					k.loop <- struct{}{}
				case <-ctx.Done():
					return
				}
			}
		}()
		go l.Run(ctx)
		for l.Status().Uplinks == nil && ctx.Err() == nil { // the loop's tickers exist after its first step
			time.Sleep(10 * time.Millisecond)
		}
		var seen uint64
		round := func() FailoverView {
			t.Helper()
			clk.Advance(uplink.Interval(cfg.Timeout))
			for ctx.Err() == nil {
				if u := l.Status().Uplinks; u != nil && u.Failover != nil && u.Failover.Checks > seen {
					seen = u.Failover.Checks
					return *u.Failover
				}
				time.Sleep(20 * time.Millisecond) // real time: the echo replies are real
			}
			t.Fatal("no round of checks")
			return FailoverView{}
		}
		if v := round(); v.State != uplink.FailoverStandby || v.Primary != uplink.HealthOK || v.Backup != uplink.HealthOK {
			t.Fatalf("healthy: %+v", v)
		}
		b.Pull(c1)
		for i := range 3 {
			v := round()
			if v.Primary != uplink.HealthFailing || (i < 2) != (v.State == uplink.FailoverStandby) {
				t.Fatalf("failing check %d: %+v", i, v)
			}
		}
		if r := failoverIn(t, ctx, be); r == nil || r.Gateway != gw2 || r.Link != a.Link("w0").Index {
			t.Fatalf("failover route %+v", r)
		}
		b.Plug(c1)
		for i := range 3 {
			if v := round(); v.Primary != uplink.HealthOK || (i < 2) != (v.State == uplink.FailoverActive) {
				t.Fatalf("good check %d: %+v", i, v)
			}
		}
		if r := failoverIn(t, ctx, be); r != nil {
			t.Fatalf("failover route stayed: %+v", r)
		}
	})
}

// failoverIn is NMB's failover route in the kernel (nil: none).
func failoverIn(t *testing.T, ctx context.Context, be *rtnl.Backend) *rtnl.Route {
	t.Helper()
	m, _ := link.Metric(link.RoleFailover)
	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range snap.Routes {
		if r.Default() && r.Owned() && r.Metric == m {
			return &r
		}
	}
	return nil
}
