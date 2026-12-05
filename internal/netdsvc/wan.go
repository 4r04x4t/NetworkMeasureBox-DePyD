//go:build !router

package netdsvc

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/pppoe"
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
	LinkSetUp(ctx context.Context, index int32, up bool) error
	LinkSetMTU(ctx context.Context, index int32, mtu uint32) error
}

// PPPoEParts open the PPPoE client's discovery socket and the kernel's session on the WAN,
// and find a link's index (pppoe.OpenDisc, pppoe.OpenKernel; fakes in tests).
type PPPoEParts struct {
	Disc  func(link string) (pppoe.DiscConn, error)
	Open  func(link string, p pppoe.Peer, mru int) (pppoe.Session, error)
	Index func(name string) (int32, error)
}

// WithPPPoE gives router mode its PPPoE WAN (wan_proto pppoe).
func (m *ModeCtl) WithPPPoE(p PPPoEParts) *ModeCtl {
	m.ap.wanPPP = &p
	return m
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
	PPPoE *pppoe.Status `json:"pppoe,omitempty"`
}

type wanRun struct {
	key    string
	st     WANStatus
	idx    int32
	static *dhcpc.Lease
	client *dhcpc.Client
	ppp    *pppoe.Client
	cancel context.CancelFunc
	done   chan struct{}
	mac    [6]byte // the link's address for the DHCP client (wan_mac's when set)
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
	key := fmt.Sprintf("%s %+v %v", link, cfg, err) // the account shows as its hash only
	if a.wan != nil && a.wan.key == key {
		return
	}
	a.stopWAN(ctx)
	r := &wanRun{key: key, idx: linkIndex(s, link), st: WANStatus{Link: link, Proto: cfg.Proto}}
	a.wan = r
	if err == nil {
		r.mac = a.applyMAC(ctx, s, link, cfg.MAC)
	}
	switch {
	case err != nil:
		r.st.State = "plan_invalid"
	case cfg.Proto == wanplan.Static:
		a.staticWAN(ctx, r, cfg)
	case cfg.Proto == wanplan.DHCP:
		a.dhcpWAN(r, s, link)
	case cfg.Proto == wanplan.PPPoE && a.wanPPP != nil:
		a.pppoeWAN(r, link, cfg.Account)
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
	mac := r.mac[:]
	if r.mac == ([6]byte{}) {
		mac = s.Links[r.idx].MAC
	}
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

// pppoeWAN runs the PPPoE client on the WAN link; its session's link carries the address.
func (a *applier) pppoeWAN(r *wanRun, link string, acc wanplan.Account) {
	p := a.wanPPP
	c := &pppoe.Client{Link: link, User: string(acc.User), Password: []byte(acc.Password), Service: acc.Service, Clock: a.clk,
		Disc: p.Disc, Open: p.Open, Host: pppHost{w: a.wanW, index: p.Index}, Logf: a.wanLogf}
	ctx, cancel := context.WithCancel(context.Background())
	r.ppp, r.cancel, r.done, r.st.State = c, cancel, make(chan struct{}), "pppoe"
	go func() { c.Run(ctx); close(r.done) }()
}

// pppHost applies an up session on its link: MTU, up, the local address and the default route
// through the link (point to point: no gateway).
type pppHost struct {
	w     WANWriter
	index func(string) (int32, error)
}

func pppRoute(idx int32) rtnl.Route {
	return rtnl.Route{Dst: netip.PrefixFrom(netip.IPv4Unspecified(), 0), Link: idx, Table: rtnl.TableMain}
}

func (h pppHost) Up(ctx context.Context, link string, u pppoe.Up) error {
	idx, err := h.index(link)
	if err != nil {
		return err
	}
	if err := h.w.LinkSetMTU(ctx, idx, uint32(u.MRU)); err != nil { // #nosec G115 -- 576..1492
		return err
	}
	if err := h.w.LinkSetUp(ctx, idx, true); err != nil {
		return err
	}
	if err := h.w.AddrLease(ctx, idx, netip.PrefixFrom(u.Local, 32), 0xffffffff, 0xffffffff); err != nil {
		return err
	}
	return h.w.RouteReplace(ctx, pppRoute(idx))
}

func (h pppHost) Down(ctx context.Context, link string, u pppoe.Up) {
	idx, err := h.index(link)
	if err != nil {
		return // the link is gone, and its address and route with it
	}
	_ = h.w.RouteDelete(ctx, pppRoute(idx), false)
	_ = h.w.AddrDel(ctx, idx, netip.PrefixFrom(u.Local, 32))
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
	if a.wan.ppp != nil {
		ps := a.wan.ppp.Status()
		st.State, st.PPPoE = "pppoe_"+ps.State, &ps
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
	if err := h.bindAddr(ctx, l, rem); err != nil {
		return err
	}
	if l.Router.IsValid() {
		return h.w.RouteReplace(ctx, h.route(l))
	}
	return nil
}

// bindAddr sets the lease's address with the remaining time as its lifetime (rem 0: forever).
func (h wanHost) bindAddr(ctx context.Context, l dhcpc.Lease, rem time.Duration) error {
	life := uint32(0xffffffff)
	if rem > 0 {
		life = uint32(min(rem/time.Second, 0xfffffffe)) // #nosec G115 -- bounded
	}
	return h.w.AddrLease(ctx, h.idx, l.Addr, life, life)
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
