package link

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/platform/linux/rtnl"
)

// DeadHold is how long a default route's link must be without a usable address of the route's
// family before the route counts as dead (brief N-01 3.5, †10 s).
const DeadHold = 10 * time.Second

// WarnEvery limits the warn lines of a failed removal per route (REQ-TS-0251).
const WarnEvery = 10 * time.Minute

const protoRA = 9 // RTPROT_RA: the kernel's, expires by itself

// Dead is one dead default route (or the dead hops of a multipath route).
type Dead struct {
	Route   rtnl.Route
	Hops    []rtnl.Hop // dead hops of a multipath route; empty for a single-path one
	Foreign bool
	Remove  bool // NMB removes it (own, or foreign on a link whose role NMB manages)
}

// RouteWriter is the part of the rtnl backend the reaper needs.
type RouteWriter interface {
	RouteDelete(ctx context.Context, r rtnl.Route, foreign bool) error
	RouteReplace(ctx context.Context, r rtnl.Route) error
}

// Reaper tracks dead default routes on Mono (N01-R07). It is not safe for concurrent use: netd
// calls it from its one event loop.
type Reaper struct {
	since    map[string]clock.Mono // hop key -> first seen without an address
	warned   map[string]clock.Mono
	Managed  func(link int32) bool // links whose role NMB manages
	Linkdown bool                  // ignore_routes_with_linkdown could not be set (NF-N01-4)
}

// NewReaper returns an empty reaper.
func NewReaper(managed func(int32) bool) *Reaper {
	return &Reaper{since: map[string]clock.Mono{}, warned: map[string]clock.Mono{}, Managed: managed}
}

func hopKey(r rtnl.Route, h rtnl.Hop) string {
	return fmt.Sprintf("%d/%s/%d/%s/%d/%d", r.Family, r.Dst, h.Link, h.Gateway, r.Metric, r.Protocol)
}

func hops(r rtnl.Route) []rtnl.Hop {
	if len(r.Hops) > 0 {
		return r.Hops
	}
	return []rtnl.Hop{{Link: r.Link, Gateway: r.Gateway, Flags: r.Flags}}
}

// Scan is DeadRoutes(): the main-table default routes whose hops have been dead for DeadHold.
// Call it on every address, link and route event with the event's Mono.
func (p *Reaper) Scan(s *rtnl.Snapshot, now clock.Mono) []Dead {
	seen := map[string]bool{}
	var out []Dead
	for _, r := range s.Routes {
		if r.Table != rtnl.TableMain || !r.Default() || r.Protocol == protoRA {
			continue
		}
		var dead []rtnl.Hop
		for _, h := range hops(r) {
			if p.hopDead(s, r, h, now, seen) {
				dead = append(dead, h)
			}
		}
		if len(dead) > 0 {
			out = append(out, p.verdict(r, dead))
		}
	}
	for k := range p.since {
		if !seen[k] {
			delete(p.since, k)
		}
	}
	return out
}

func (p *Reaper) hopDead(s *rtnl.Snapshot, r rtnl.Route, h rtnl.Hop, now clock.Mono, seen map[string]bool) bool {
	fam := 6
	if r.Dst.Addr().Is4() {
		fam = 4
	}
	_, ok := s.UsableAddr(h.Link, fam)
	down := p.Linkdown && r.Owned() && h.Flags&rtnl.RouteLinkDown != 0
	if ok && !down {
		return false
	}
	k := hopKey(r, h)
	seen[k] = true
	first, had := p.since[k]
	if !had {
		p.since[k] = now
		return false
	}
	return now.Sub(first) >= DeadHold
}

func (p *Reaper) verdict(r rtnl.Route, dead []rtnl.Hop) Dead {
	d := Dead{Route: r, Foreign: !r.Owned()}
	if len(r.Hops) > 0 {
		d.Hops = dead
	}
	d.Remove = r.Owned()
	if d.Foreign && p.Managed != nil {
		d.Remove = true
		for _, h := range dead {
			d.Remove = d.Remove && p.Managed(h.Link)
		}
	}
	return d
}

// Removed is the event default_route_removed (brief 3.5), sent after the kernel's ACK.
type Removed struct {
	Link     int32
	Gateway  netip.Addr
	Metric   uint32
	Protocol uint8
	Foreign  bool
}

// Reap removes the dead routes that Remove says: the exact selector, or for a multipath route a
// replace with the remaining hops. warn is called for a failure at most once per WarnEvery per
// route.
func (p *Reaper) Reap(ctx context.Context, w RouteWriter, dead []Dead, now clock.Mono,
	warn func(Dead, error)) []Removed {
	var out []Removed
	for _, d := range dead {
		if !d.Remove {
			continue
		}
		if err := remove(ctx, w, d); err != nil {
			p.warnOnce(d, err, now, warn)
			continue
		}
		for _, h := range hops(d.Route) {
			if len(d.Hops) == 0 || contains(d.Hops, h) {
				out = append(out, Removed{Link: h.Link, Gateway: h.Gateway, Metric: d.Route.Metric,
					Protocol: d.Route.Protocol, Foreign: d.Foreign})
			}
		}
	}
	return out
}

func remove(ctx context.Context, w RouteWriter, d Dead) error {
	if len(d.Hops) == 0 || len(d.Hops) == len(d.Route.Hops) {
		return w.RouteDelete(ctx, d.Route, d.Foreign)
	}
	r := d.Route
	r.Hops = nil
	for _, h := range d.Route.Hops {
		if !contains(d.Hops, h) {
			r.Hops = append(r.Hops, h)
		}
	}
	return w.RouteReplace(ctx, r)
}

func (p *Reaper) warnOnce(d Dead, err error, now clock.Mono, warn func(Dead, error)) {
	k := hopKey(d.Route, hops(d.Route)[0])
	if last, ok := p.warned[k]; ok && now.Sub(last) < WarnEvery {
		return
	}
	p.warned[k] = now
	if warn != nil {
		warn(d, err)
	}
}

func contains(hs []rtnl.Hop, h rtnl.Hop) bool {
	for _, x := range hs {
		if x.Link == h.Link && x.Gateway == h.Gateway {
			return true
		}
	}
	return false
}
