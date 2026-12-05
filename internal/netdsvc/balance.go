//go:build !router

package netdsvc

import (
	"context"
	"net/netip"

	"nmb/netd/uplink"
	"nmb/platform/linux/rtnl"
)

// WAN load balancing (package GAPS-6 item 2; Python's netd/modes.py _apply_wan2_routing
// loadbalance): with wan_mode loadbalance and a backup WAN, the failover's health checks run as
// they do for failover (failover.go), and netd keeps one route of its own at the failover's
// metric (10, below the links' own defaults):
//
//   - both WANs answer: a multipath default route, one next hop via each WAN's gateway
//     (weight 1 each; the kernel spreads flows by their hash, so one connection stays on one WAN);
//   - only the backup answers: the failover route via the backup alone;
//   - only the primary answers: no route of its own (the primary's default carries the traffic);
//   - the primary counts as failed after the failover's Hysteresis failed checks in a row and as
//     back after as many good ones (uplink.Machine); a check that could not be made changes nothing.
//
// Nothing else of the links is changed; leaving loadbalance removes the route (failoverOff).

// Balance states of the view (FailoverView.State in loadbalance mode).
const (
	BalanceBoth    = "balancing"    // the multipath route spreads the traffic over both WANs
	BalancePrimary = "primary_only" // the backup failed: the primary alone
	BalanceBackup  = "backup_only"  // the primary failed: the backup alone
)

// balanceResult runs one round of loadbalance: the route the health asks for, when it differs.
func (l *Loop) balanceResult(ctx context.Context, h health, s *rtnl.Snapshot, c uplink.Config) {
	f := &l.fo
	now := l.Clock.Mono()
	primaryOK := h.primary == uplink.HealthOK || h.primary == uplink.HealthUnknown && !f.m.OnBackup()
	f.m.Observe(now, uplink.Interval(c.Timeout), primaryOK, h.backup == uplink.HealthOK)
	if h.primary == uplink.HealthUnknown || h.backup == uplink.HealthUnknown {
		return
	}
	want, state := balanceWant(s, c, !f.m.OnBackup(), h.backup == uplink.HealthOK)
	have, haveOK := ownDefault4(s)
	switch {
	case !want.Dst.IsValid() && haveOK:
		if err := l.Kernel.RouteDelete(ctx, have, false); err != nil {
			l.log("netd_balance_route_failed")
			return
		}
	case want.Dst.IsValid() && (state != f.view.State || !haveOK || !sameRoute(want, have)):
		// a change of state always writes: the snapshot may still show the route before it
		if err := l.Kernel.RouteReplace(ctx, want); err != nil {
			l.log("netd_balance_route_failed")
			return
		}
	}
	if state != f.view.State {
		l.log("netd_balance_" + state)
	}
	tgt, _ := firstV4(c.Targets)
	f.checks++
	f.view = FailoverView{State: state, Primary: h.primary, Backup: h.backup, Target: tgt.String(), Checks: f.checks}
}

// balanceWant is the route for the health (an invalid Dst: none) and the state it gives.
func balanceWant(s *rtnl.Snapshot, c uplink.Config, primOK, backUp bool) (rtnl.Route, string) {
	back, backOK := failoverRoute(s, c)
	backOK = backOK && backUp
	pidx := linkIndex(s, c.Primary)
	pgw := linkGateway4(s, pidx)
	switch {
	case primOK && backOK && pgw.IsValid():
		return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: back.Dst, Metric: back.Metric, Protocol: rtnl.ProtoNMB,
			Hops: []rtnl.Hop{{Link: pidx, Gateway: pgw}, {Link: back.Link, Gateway: back.Gateway}}}, BalanceBoth
	case !primOK && backOK:
		return back, BalanceBackup
	}
	return rtnl.Route{}, BalancePrimary
}

// linkGateway4 is the IPv4 gateway of the link's own default route in the main table (not NMB's).
func linkGateway4(s *rtnl.Snapshot, idx int32) netip.Addr {
	if idx == 0 {
		return netip.Addr{}
	}
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && !r.Owned() && r.Link == idx && r.Gateway.Is4() {
			return r.Gateway
		}
	}
	return netip.Addr{}
}

// ownDefault4 is NMB's IPv4 default route at the failover's metric, single or multipath.
func ownDefault4(s *rtnl.Snapshot) (rtnl.Route, bool) {
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && r.Owned() && r.Metric == failoverMetric() && r.Dst.Addr().Is4() {
			return r, true
		}
	}
	return rtnl.Route{}, false
}

// sameRoute: the same path or the same next hops in the same order.
func sameRoute(a, b rtnl.Route) bool {
	if len(a.Hops) != len(b.Hops) || a.Link != b.Link || a.Gateway != b.Gateway {
		return false
	}
	for i := range a.Hops {
		if a.Hops[i].Link != b.Hops[i].Link || a.Hops[i].Gateway != b.Hops[i].Gateway || a.Hops[i].Weight != b.Hops[i].Weight {
			return false
		}
	}
	return true
}
