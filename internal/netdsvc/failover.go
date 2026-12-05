//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nmb/netd/link"
	"nmb/netd/uplink"
	"nmb/platform/linux/rtnl"
)

// WAN failover (package G5b; Python's netd/modes.py check_wan_failover): with wan_mode failover
// and a backup WAN, netd checks the first IPv4 detection target out of the primary WAN and out
// of the backup, each with its own bound echo socket, in a goroutine of its own; the loop takes
// the results, runs uplink.Machine and writes the one failover default route (link.RoleFailover,
// metric 10, via the backup's gateway) with its RouteReplace and RouteDelete. Nothing else of
// the links is changed.

// EchoCheck checks target out of link, waiting up to wait for the reply (uplink.Check).
type EchoCheck func(link string, target netip.Addr, wait time.Duration) error

// FailoverView is the failover part of the uplink view.
type FailoverView struct {
	State   string `json:"state"`
	Primary string `json:"primary_health"`
	Backup  string `json:"backup_health"`
	Target  string `json:"target,omitempty"`
	Checks  uint64 `json:"checks"` // rounds of checks since netd started
	// SinceSec is how long ago the last switch was (absent: none since netd started).
	SinceSec *int64 `json:"since_sec,omitempty"`
}

// health is one round of checks.
type health struct {
	primary, backup string
}

// failover is the loop's failover state; results is made in Run (one round at a time).
type failover struct {
	m       uplink.Machine
	resumed bool // an earlier run's route was looked for
	busy    bool // a round of checks runs
	checks  uint64
	results chan health
	view    FailoverView
	mode    string // the wan_mode the state is of (failover or loadbalance)
}

// twoWAN: the modes that use the backup WAN.
func twoWAN(mode string) bool { return mode == uplink.ModeFailover || mode == uplink.ModeLoadBalance }

// failoverMetric is the failover route's metric (Python's 10).
func failoverMetric() uint32 { m, _ := link.Metric(link.RoleFailover); return m }

// failoverTick starts a round of checks when one is due (called every ConfirmCheck).
func (l *Loop) failoverTick(ctx context.Context, s *rtnl.Snapshot) {
	if l.Uplinks == nil || l.Echo == nil || s == nil {
		return
	}
	f := &l.fo
	c, err := l.Uplinks()
	if err != nil || !twoWAN(c.Mode) || c.Backup == "" || c.Primary == "" {
		l.failoverOff(ctx, s)
		return
	}
	if f.mode != "" && c.Mode != f.mode { // a switch between failover and loadbalance starts afresh
		l.failoverOff(ctx, s)
	}
	f.mode = c.Mode
	now := l.Clock.Mono()
	if !f.resumed && c.Mode == uplink.ModeFailover {
		f.resumed = true
		if _, ok := ownFailoverRoute(s, c.Backup); ok {
			f.m.Resume(now) // netd restarted while the failover route was in place
		}
	}
	target, ok := firstV4(c.Targets)
	if !ok {
		f.view = FailoverView{State: foState(&f.m), Primary: uplink.HealthUnknown, Backup: uplink.HealthUnknown}
		return
	}
	if f.busy || !f.m.Due(now) {
		return
	}
	f.busy = true
	wait := min(uplink.CheckWait, uplink.Interval(c.Timeout))
	echoCheck := l.Echo
	go func() {
		var wg sync.WaitGroup
		var h health
		wg.Add(2)
		go func() { defer wg.Done(); h.primary = healthOf(echoCheck(c.Primary, target, wait)) }()
		go func() { defer wg.Done(); h.backup = healthOf(echoCheck(c.Backup, target, wait)) }()
		wg.Wait()
		f.results <- h // buffered for the one round in flight
	}()
}

// failoverResult runs the machine on one round and writes the route it asks for.
func (l *Loop) failoverResult(ctx context.Context, h health, s *rtnl.Snapshot) {
	f := &l.fo
	f.busy = false
	c, err := l.Uplinks()
	if err != nil || !twoWAN(c.Mode) || c.Mode != f.mode || s == nil {
		return
	}
	if c.Mode == uplink.ModeLoadBalance {
		l.balanceResult(ctx, h, s, c)
		return
	}
	now := l.Clock.Mono()
	r, haveRoute := failoverRoute(s, c)
	usable := haveRoute && h.backup != uplink.HealthFailing
	primaryOK := h.primary == uplink.HealthOK
	if h.primary == uplink.HealthUnknown {
		primaryOK = !f.m.OnBackup() // no check could be made: stay where the route is
	}
	switch f.m.Observe(now, uplink.Interval(c.Timeout), primaryOK, usable) {
	case uplink.EventFailover:
		if err := l.Kernel.RouteReplace(ctx, r); err != nil {
			l.log("netd_failover_route_failed")
			f.m.Reset()
		} else {
			l.log("netd_wan_failover")
		}
	case uplink.EventRestore:
		if old, ok := ownFailoverRoute(s, c.Backup); ok {
			if err := l.Kernel.RouteDelete(ctx, old, false); err != nil {
				l.log("netd_failover_route_failed")
				f.m.Resume(now)
				break
			}
		}
		l.log("netd_wan_restored")
	}
	tgt, _ := firstV4(c.Targets)
	f.checks++
	f.view = FailoverView{State: foState(&f.m), Primary: h.primary, Backup: h.backup, Target: tgt.String(), Checks: f.checks}
	if since := f.m.Since(); !since.IsZero() {
		sec := int64(now.Sub(since) / time.Second)
		f.view.SinceSec = &sec
	}
}

// failoverOff removes NMB's failover routes when failover is no longer wanted: the one of this
// run, and at start one an earlier run left (metric 10 belongs to the failover role only).
func (l *Loop) failoverOff(ctx context.Context, s *rtnl.Snapshot) {
	f := &l.fo
	if (f.m.OnBackup() || !f.resumed || f.mode == uplink.ModeLoadBalance) && !l.removeFailoverRoutes(ctx, s) {
		return
	}
	f.mode = ""
	f.m.Reset()
	f.resumed = true
	f.view = FailoverView{State: uplink.FailoverOff, Primary: uplink.HealthUnknown, Backup: uplink.HealthUnknown}
}

// removeFailoverRoutes deletes NMB's failover route of every link; false when a delete failed.
func (l *Loop) removeFailoverRoutes(ctx context.Context, s *rtnl.Snapshot) bool {
	if r, ok := ownDefault4(s); ok && len(r.Hops) > 0 { // loadbalance's multipath route
		if err := l.Kernel.RouteDelete(ctx, r, false); err != nil {
			l.log("netd_failover_route_failed")
			return false
		}
	}
	for idx := range s.Links {
		r, ok := ownFailoverRouteIdx(s, idx)
		if !ok {
			continue
		}
		if err := l.Kernel.RouteDelete(ctx, r, false); err != nil {
			l.log("netd_failover_route_failed")
			return false
		}
		l.log("netd_wan_restored")
	}
	return true
}

// failoverRoute is the route to put on the backup: via wan2_gateway, else via the gateway of the
// backup's own IPv4 default route. ok is false when the backup has no link or no gateway.
func failoverRoute(s *rtnl.Snapshot, c uplink.Config) (rtnl.Route, bool) {
	idx := linkIndex(s, c.Backup)
	if idx == 0 {
		return rtnl.Route{}, false
	}
	gw := c.Gateway
	for _, r := range s.Routes {
		if !gw.IsValid() && r.Table == rtnl.TableMain && r.Default() && r.Link == idx && r.Gateway.Is4() {
			gw = r.Gateway
		}
	}
	if !gw.Is4() {
		return rtnl.Route{}, false
	}
	return rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: gw, Link: idx, Metric: failoverMetric(), Protocol: rtnl.ProtoNMB}, true
}

// ownFailoverRoute is NMB's failover route on the named link, if the kernel has one.
func ownFailoverRoute(s *rtnl.Snapshot, name string) (rtnl.Route, bool) {
	idx := linkIndex(s, name)
	if idx == 0 {
		return rtnl.Route{}, false
	}
	return ownFailoverRouteIdx(s, idx)
}

func ownFailoverRouteIdx(s *rtnl.Snapshot, idx int32) (rtnl.Route, bool) {
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && r.Owned() && r.Link == idx && r.Metric == failoverMetric() && r.Dst.Addr().Is4() {
			return r, true
		}
	}
	return rtnl.Route{}, false
}

func firstV4(ts []netip.Addr) (netip.Addr, bool) {
	for _, a := range ts {
		if a.Is4() {
			return a, true
		}
	}
	return netip.Addr{}, false
}

func healthOf(err error) string {
	switch {
	case err == nil:
		return uplink.HealthOK
	case errors.Is(err, uplink.ErrUnavailable):
		return uplink.HealthUnknown
	}
	return uplink.HealthFailing
}

func foState(m *uplink.Machine) string {
	if m.OnBackup() {
		return uplink.FailoverActive
	}
	return uplink.FailoverStandby
}
