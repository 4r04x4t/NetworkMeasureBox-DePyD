//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/netd/uplink"
	"nmb/platform/linux/tune"
)

// GAPS-6 item 2 on a real kernel namespace: with both WANs answering, netd's multipath default
// route (metric 10) has one next hop via each ISP; with isp1's cable pulled, 3 failed checks
// leave the route via isp2 alone; with the cable back, 3 good checks bring the multipath back.
func TestLoadBalanceInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, c1, gw2, target := failoverBed(b)
		be, w, sys := boxKernel(t, a)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 90*time.Second))
		defer stop()
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{}, 64)}
		cfg := uplink.Config{Primary: "v0", Backup: "w0", Mode: uplink.ModeLoadBalance, Timeout: 15 * time.Second,
			Targets: []netip.Addr{target}}
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow,
			Uplinks: func() (uplink.Config, error) { return cfg, nil }, Echo: echoIn(a), Logf: func(c string) { t.Log(c) }}
		go passNotices(ctx, w.Notices(), k)
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		for l.Status().Uplinks == nil && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		r := &checkRounds{t: t, ctx: ctx, clk: clk, l: l, every: uplink.Interval(cfg.Timeout)}
		if v := r.next(); v.State != BalanceBoth {
			t.Fatalf("healthy: %+v", v)
		}
		if rt := failoverIn(t, ctx, be); rt == nil || len(rt.Hops) != 2 || rt.Hops[0].Link != a.Link("v0").Index || rt.Hops[1].Gateway != gw2 {
			t.Fatalf("multipath route %+v", rt)
		}
		b.Pull(c1)
		var v FailoverView
		for range failoverChecks {
			v = r.next()
		}
		if rt := failoverIn(t, ctx, be); v.State != BalanceBackup || rt == nil || len(rt.Hops) != 0 || rt.Gateway != gw2 {
			t.Fatalf("backup only: %+v %+v", v, rt)
		}
		b.Plug(c1)
		for range failoverChecks {
			v = r.next()
		}
		if rt := failoverIn(t, ctx, be); v.State != BalanceBoth || rt == nil || len(rt.Hops) != 2 {
			t.Fatalf("back to both: %+v %+v", v, rt)
		}
		cfg.Mode = uplink.ModeSingle
		r.clk.Advance(r.every)
		for i := 0; i < 100 && failoverIn(t, ctx, be) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if rt := failoverIn(t, ctx, be); rt != nil {
			t.Fatalf("single mode kept the route: %+v", rt)
		}
	})
}
