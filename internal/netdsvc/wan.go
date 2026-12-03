//go:build !router

package netdsvc

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	wanplan "nmb/internal/netd/wan"
	"nmb/platform/linux/rtnl"
)

// WANWriter is what the WAN uplink writes (the rtnl backend): the address with its lifetime,
// the default route, and their removal; everything with protocol 229.
type WANWriter interface {
	AddrLease(ctx context.Context, index int32, p netip.Prefix, valid, preferred uint32) error
	AddrDel(ctx context.Context, index int32, p netip.Prefix) error
	RouteReplace(ctx context.Context, r rtnl.Route) error
	RouteDelete(ctx context.Context, r rtnl.Route, foreign bool) error
}

// OpenDHCP opens the DHCP client's socket on a link (dhcpc.Open; a fake in tests).
type OpenDHCP func(link string) (dhcpc.Conn, error)

// WANStatus is the WAN uplink's state for the status answer (no address of the owner's static
// plan is secret, but nothing beyond the state and the lease's own values is shown).
type WANStatus struct {
	Link  string        `json:"link"`
	Proto string        `json:"proto"`
	State string        `json:"state"` // static, dhcp states (dhcpc.Status), not_built, plan_invalid, failed
	DHCP  *dhcpc.Status `json:"dhcp,omitempty"`
}

type wanRun struct {
	key    string
	st     WANStatus
	idx    int32
	static *dhcpc.Lease
	client *dhcpc.Client
	cancel context.CancelFunc
	done   chan struct{}
}

// WithWAN gives router mode its WAN uplink (package N-03 WAN; brief N-03 3.3 step 4, N-05 4.2
// and 4.3): plan reads [network] wan_*, w writes, open makes the DHCP client's socket.
func (m *ModeCtl) WithWAN(plan func() (wanplan.Config, error), w WANWriter, open OpenDHCP, clk clock.Clock, logf func(string)) *ModeCtl {
	m.ap.wanPlan, m.ap.wanW, m.ap.wanOpen, m.ap.clk, m.ap.wanLog = plan, w, open, clk, logf
	return m
}

// WithWANLease keeps the DHCP lease across a restart in path and probes an address before it
// is used (nil: no probe). Brief N-05 4.2.2.
func (m *ModeCtl) WithWANLease(path string, probe func(link string, mac [6]byte) dhcpc.Prober) *ModeCtl {
	m.ap.wanLease, m.ap.wanProbe = path, probe
	return m
}

// startWAN brings the WAN's address up after the guard is verified (step 4 runs only after
// step 1). It never fails the switch: router mode without internet is valid (N-03 3.3).
func (a *applier) startWAN(ctx context.Context, s *rtnl.Snapshot, link string) {
	if a.wanPlan == nil || a.wanW == nil {
		return
	}
	cfg, err := a.wanPlan()
	key := fmt.Sprintf("%s %+v %v", link, cfg, err)
	if a.wan != nil && a.wan.key == key {
		return
	}
	a.stopWAN(ctx)
	r := &wanRun{key: key, idx: linkIndex(s, link), st: WANStatus{Link: link, Proto: cfg.Proto}}
	a.wan = r
	switch {
	case err != nil:
		r.st.State = "plan_invalid"
	case cfg.Proto == wanplan.Static:
		a.staticWAN(ctx, r, cfg)
	case cfg.Proto == wanplan.DHCP:
		a.dhcpWAN(r, s, link)
	default:
		r.st.State = "not_built" // PPPoE: the link is left alone
	}
	a.wanLogf("netd_wan_" + r.st.State)
}

func (a *applier) staticWAN(ctx context.Context, r *wanRun, cfg wanplan.Config) {
	l := dhcpc.Lease{Addr: cfg.Addr, Router: cfg.Gateway}
	h := wanHost{w: a.wanW, idx: r.idx}
	if err := h.Bind(ctx, l, 0); err != nil {
		h.Drop(ctx, l)
		r.st.State = "failed"
		return
	}
	r.static, r.st.State = &l, "static"
}

func (a *applier) dhcpWAN(r *wanRun, s *rtnl.Snapshot, link string) {
	mac := s.Links[r.idx].MAC
	conn, err := a.wanOpen(link)
	if err != nil || len(mac) != 6 {
		if conn != nil {
			_ = conn.Close()
		}
		r.st.State = "failed"
		return
	}
	c := &dhcpc.Client{MAC: [6]byte(mac), Clock: a.clk, Conn: conn, Apply: wanHost{w: a.wanW, idx: r.idx}, Logf: a.wanLogf}
	if a.wanLease != "" {
		c.Store = dhcpc.FileStore{Path: a.wanLease, Link: link, MAC: c.MAC}
	}
	if a.wanProbe != nil {
		c.Probe = a.wanProbe(link, c.MAC)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.client, r.cancel, r.done, r.st.State = c, cancel, make(chan struct{}), "dhcp"
	go func() { c.Run(ctx); close(r.done) }()
}

// stopWAN ends the client (which drops its lease) or removes the static address and route.
func (a *applier) stopWAN(ctx context.Context) {
	r := a.wan
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
		<-r.done
	}
	if r.static != nil {
		wanHost{w: a.wanW, idx: r.idx}.Drop(ctx, *r.static)
	}
	a.wan = nil
}

func (a *applier) wanStatus() *WANStatus {
	if a.wan == nil {
		return nil
	}
	st := a.wan.st
	if a.wan.client != nil {
		ds := a.wan.client.Status()
		st.State, st.DHCP = ds.State, &ds
	}
	return &st
}

func (a *applier) wanLogf(code string) {
	if a.wanLog != nil {
		a.wanLog(code)
	}
}

// wanHost applies a lease on the WAN link: the address with the lease as its lifetime (the
// kernel removes it at the end even when nmb-netd is gone) and the default route of router
// mode's WAN (main table, metric 0: N-01's router_wan).
type wanHost struct {
	w   WANWriter
	idx int32
}

func (h wanHost) route(l dhcpc.Lease) rtnl.Route {
	return rtnl.Route{Dst: netip.PrefixFrom(netip.IPv4Unspecified(), 0), Gateway: l.Router, Link: h.idx, Table: rtnl.TableMain}
}

// Bind sets the address (rem 0: forever) and, with a router, the default route.
func (h wanHost) Bind(ctx context.Context, l dhcpc.Lease, rem time.Duration) error {
	life := uint32(0xffffffff)
	if rem > 0 {
		life = uint32(min(rem/time.Second, 0xfffffffe)) // #nosec G115 -- bounded
	}
	if err := h.w.AddrLease(ctx, h.idx, l.Addr, life, life); err != nil {
		return err
	}
	if l.Router.IsValid() {
		return h.w.RouteReplace(ctx, h.route(l))
	}
	return nil
}

// Drop removes the default route and the address; one already gone is fine.
func (h wanHost) Drop(ctx context.Context, l dhcpc.Lease) {
	if !l.Addr.IsValid() {
		return
	}
	if l.Router.IsValid() {
		_ = h.w.RouteDelete(ctx, h.route(l), false)
	}
	_ = h.w.AddrDel(ctx, h.idx, l.Addr)
}
