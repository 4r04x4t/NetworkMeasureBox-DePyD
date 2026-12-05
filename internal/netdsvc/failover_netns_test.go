//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	nmbclock "nmb/internal/clock"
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
		a, c1, gw2, target := failoverBed(b)
		be, w, sys := boxKernel(t, a)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 90*time.Second))
		defer stop()
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{}, 64)}
		cfg := uplink.Config{Primary: "v0", Backup: "w0", Mode: uplink.ModeFailover, Timeout: 15 * time.Second,
			Targets: []netip.Addr{target}}
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow,
			Uplinks: func() (uplink.Config, error) { return cfg, nil }, Echo: echoIn(a)}
		go passNotices(ctx, w.Notices(), k) // subscribed before the watcher's first publish
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		for l.Status().Uplinks == nil && ctx.Err() == nil { // the loop's tickers exist after its first step
			time.Sleep(10 * time.Millisecond)
		}
		r := &checkRounds{t: t, ctx: ctx, clk: clk, l: l, every: uplink.Interval(cfg.Timeout)}
		if v := r.next(); v.State != uplink.FailoverStandby || v.Primary != uplink.HealthOK || v.Backup != uplink.HealthOK {
			t.Fatalf("healthy: %+v", v)
		}
		b.Pull(c1)
		r.expect("failing check", uplink.HealthFailing, uplink.FailoverStandby)
		if rt := failoverIn(t, ctx, be); rt == nil || rt.Gateway != gw2 || rt.Link != a.Link("w0").Index {
			t.Fatalf("failover route %+v", rt)
		}
		b.Plug(c1)
		r.expect("good check", uplink.HealthOK, uplink.FailoverActive)
		if rt := failoverIn(t, ctx, be); rt != nil {
			t.Fatalf("failover route stayed: %+v", rt)
		}
	})
}

// failoverChecks is how many checks in a row switch the failover route.
const failoverChecks = 3

// failoverBed: box a with the primary WAN v0 to isp1 and the backup w0 to isp2, both ISPs
// answering the target. It gives a, the primary's cable, the backup gateway and the target.
func failoverBed(b *netns.Bed) (a *netns.Node, c1 *netns.Cable, gw2, target netip.Addr) {
	a, isp1, isp2 := b.Node("a"), b.Node("isp1"), b.Node("isp2")
	c1 = b.Cable(a, "v0", isp1, "i0")
	b.Cable(a, "w0", isp2, "j0")
	gw1 := wan(1)
	gw2 = reserved.IPv4(reserved.BlockISP, 1)
	target = reserved.IPv4(reserved.BlockInternet, 9)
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
	return a, c1, gw2, target
}

// echoIn runs the real echo check inside node a.
func echoIn(a *netns.Node) func(string, netip.Addr, time.Duration) error {
	return func(ln string, tg netip.Addr, wait time.Duration) error {
		var e error
		_ = a.Do(func() error { e = uplink.Check(nmbclock.New(nil, nil), ln, tg, wait); return nil })
		return e
	}
}

// passNotices passes every kernel event of w on to the loop until ctx ends.
func passNotices(ctx context.Context, notices <-chan struct{}, k *tee) {
	for {
		select {
		case <-notices:
			k.loop <- struct{}{}
		case <-ctx.Done():
			return
		}
	}
}

// checkRounds advances the fake clock one check interval at a time and waits for the loop's
// next round of real echo checks.
type checkRounds struct {
	t     *testing.T
	ctx   context.Context
	clk   *clock.FakeClock
	l     *Loop
	every time.Duration
	seen  uint64
}

func (r *checkRounds) next() FailoverView {
	r.t.Helper()
	r.clk.Advance(r.every)
	for r.ctx.Err() == nil {
		if u := r.l.Status().Uplinks; u != nil && u.Failover != nil && u.Failover.Checks > r.seen {
			r.seen = u.Failover.Checks
			return *u.Failover
		}
		time.Sleep(20 * time.Millisecond) // real time: the echo replies are real
	}
	r.t.Fatal("no round of checks")
	return FailoverView{}
}

// expect runs failoverChecks rounds: each sees the primary in health h, and the state stays
// before until the last round switches it.
func (r *checkRounds) expect(what, h, before string) {
	r.t.Helper()
	for i := range failoverChecks {
		if v := r.next(); v.Primary != h || (i < failoverChecks-1) != (v.State == before) {
			r.t.Fatalf("%s %d: %+v", what, i, v)
		}
	}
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
