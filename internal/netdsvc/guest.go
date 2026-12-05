//go:build !router

package netdsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netd/dhcpc"
	probereach "nmb/internal/netd/reach"
	"nmb/internal/netd/wifi"
	"nmb/platform/linux/nl80211"
	"nmb/platform/linux/rtnl"
)

// The guest receiver verbs (package GAPS-6 item 1): the box joins the owner's upstream guest
// Wi-Fi as a client on a second interface while it stays on the wired LAN. guest.status,
// guest.scan, guest.connect (the [guest_wifi] network), guest.disconnect, guest.join (a scanned
// or hidden network, passphrase once over the root/nmbd socket), the saved networks and
// guest.probe (round trips on both links and the isolation check). The receiver is never an
// access point and never takes the [wifi] manage interface.
const (
	OpGuestStatus     = "guest.status"
	OpGuestScan       = "guest.scan"
	OpGuestConnect    = "guest.connect"
	OpGuestDisconnect = "guest.disconnect"
	OpGuestJoin       = "guest.join"
	OpGuestSaved      = "guest.saved"
	OpGuestActivate   = "guest.saved.activate"
	OpGuestDelete     = "guest.saved.delete"
	OpGuestProbe      = "guest.probe"
	// GuestDir is the receiver's own wpa_supplicant folder; GuestSavedFile its saved networks.
	GuestDir       = "/run/nmb-netd/guest"
	GuestSavedFile = "/var/lib/nmb-netd/guest-saved.json" // #nosec G101 -- a path, not a credential
	guestProbeN    = 5
	guestProbeMax  = 40 * time.Second
)

// GuestLease is the guest link's DHCP state (no hardware address).
type GuestLease struct {
	State   string `json:"state"`
	Addr    string `json:"addr,omitempty"`
	Gateway string `json:"gateway,omitempty"`
}

// GuestReply is the receiver's answer.
type GuestReply struct {
	Off     string             `json:"off,omitempty"` // wifi.GuestOff*: why the receiver is not running
	Iface   string             `json:"iface,omitempty"`
	Metric  uint32             `json:"metric,omitempty"`
	Station wifi.Status        `json:"station"`
	Lease   *GuestLease        `json:"lease,omitempty"`
	Wired   string             `json:"wired_link,omitempty"`
	Scan    []nl80211.BSS      `json:"scan,omitempty"`
	Saved   []SavedNet         `json:"saved,omitempty"`
	Probe   *probereach.Report `json:"probe,omitempty"`
	Error   string             `json:"error,omitempty"`
}

// guestCtl keeps the receiver on [guest_wifi]: its own wpa_supplicant, a DHCP client on the
// guest link while it is connected, and the last probe round.
type guestCtl struct {
	st     *wifi.Station
	plan   func() (wifi.GuestPlan, error)
	saved  *savedStore
	w      WANWriter
	open   OpenDHCP
	k      guestKernel
	wired  func() string // the measuring (wired) link
	scan   func(ctx context.Context, iface string) []nl80211.BSS
	ping   probereach.Pinger
	dial   probereach.Dialer
	clk    clock.Clock
	logf   func(string)
	mu     sync.Mutex
	cur    wifi.GuestPlan
	set    bool
	err    error
	dhcp   *guestDHCP
	last   *probereach.Report
	probes sync.Mutex
}

type guestDHCP struct {
	link   string
	c      *dhcpc.Client
	cancel context.CancelFunc
	done   chan struct{}
}

func (g *guestCtl) sync(ctx context.Context) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, err := g.plan()
	g.err = err
	if err == nil && g.set && p.Station.Sum == g.cur.Station.Sum {
		g.followLocked(ctx)
		return
	}
	if err == nil && p.Iface() != g.cur.Iface() {
		g.stopDHCPLocked()
	}
	g.st.Apply(ctx, p.Station, err)
	if err == nil {
		g.cur, g.set = p, true
	}
	g.followLocked(ctx)
}

// followLocked runs the DHCP client while the station is connected and ends it otherwise.
func (g *guestCtl) followLocked(ctx context.Context) {
	s := g.st.Refresh(ctx)
	up := s.State == wifi.StateConnected && g.cur.Iface() != ""
	switch {
	case up && g.dhcp == nil:
		g.startDHCPLocked(g.cur.Iface())
	case !up && g.dhcp != nil:
		g.stopDHCPLocked()
	}
}

func (g *guestCtl) startDHCPLocked(link string) {
	ifi, err := net.InterfaceByName(link)
	if err != nil || len(ifi.HardwareAddr) != 6 {
		return
	}
	conn, err := g.open(link)
	if err != nil {
		g.logf("netd_guest_dhcp_failed")
		return
	}
	c := &dhcpc.Client{MAC: [6]byte(ifi.HardwareAddr), Clock: g.clk, Conn: conn, Logf: g.logf,
		Apply: guestHost{w: g.w, idx: int32(ifi.Index), metric: g.cur.Metric}} // #nosec G115 -- an interface index
	ctx, cancel := context.WithCancel(context.Background())
	d := &guestDHCP{link: link, c: c, cancel: cancel, done: make(chan struct{})}
	g.dhcp = d
	go func() { c.Run(ctx); close(d.done) }()
	g.logf("netd_guest_dhcp_start")
}

func (g *guestCtl) stopDHCPLocked() {
	if g.dhcp == nil {
		return
	}
	g.dhcp.cancel()
	<-g.dhcp.done
	g.dhcp = nil
	g.logf("netd_guest_dhcp_stop")
}

func (g *guestCtl) run(ctx context.Context) {
	g.sync(ctx)
	t := g.clk.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.stopDHCPLocked()
			g.mu.Unlock()
			g.st.Stop()
			return
		case <-t.C():
			g.sync(ctx)
		}
	}
}

// linkUp is the guest link while it holds a lease ("" otherwise): the LAN explorer adds it.
func (g *guestCtl) linkUp() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.dhcp == nil {
		return ""
	}
	if s := g.dhcp.c.Status(); s.Lease == nil {
		return ""
	}
	return g.dhcp.link
}

// call runs one verb.
func (g *guestCtl) call(ctx context.Context, r WifiRequest) GuestReply {
	var rep GuestReply
	if r.Op == OpGuestProbe {
		rep.Error = g.probe(ctx)
	} else {
		rep.Error = g.verb(ctx, r, &rep)
	}
	g.mu.Lock()
	g.followLocked(ctx)
	g.fillLocked(ctx, &rep)
	g.mu.Unlock()
	return rep
}

func (g *guestCtl) verb(ctx context.Context, r WifiRequest, rep *GuestReply) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err != nil {
		return "plan_invalid"
	}
	var err error
	switch r.Op {
	case OpGuestStatus:
		return ""
	case OpGuestSaved:
		rep.Saved = g.saved.view()
		return ""
	case OpGuestDelete:
		return g.saved.remove(r.SSID)
	case OpGuestScan:
		err = g.st.Scan(ctx)
	case OpGuestConnect:
		err = g.st.Connect(ctx)
	case OpGuestDisconnect:
		g.stopDHCPLocked()
		err = g.st.Disconnect(ctx)
	case OpGuestActivate:
		n, ok := g.saved.find(r.SSID)
		if !ok {
			return ErrCodeNotSaved
		}
		err = g.st.Join(ctx, n)
	case OpGuestJoin:
		n, code := joinNet(r)
		if code != "" {
			return code
		}
		if r.Save {
			if code := g.saved.put(n); code != "" {
				return code
			}
		}
		g.stopDHCPLocked() // a new network: a new lease
		err = g.st.Join(ctx, n)
	}
	return stationCode(err)
}

// fillLocked adds the state to an answer.
func (g *guestCtl) fillLocked(ctx context.Context, rep *GuestReply) {
	rep.Off, rep.Iface, rep.Metric = g.cur.Off, g.cur.Iface(), g.cur.Metric
	if g.err != nil {
		rep.Off = wifi.StateNoPlan
	}
	rep.Station = g.st.Refresh(ctx)
	rep.Wired = g.wired()
	if g.dhcp != nil {
		s := g.dhcp.c.Status()
		l := &GuestLease{State: s.State}
		if s.Lease != nil {
			l.Addr = s.Lease.Addr.String()
			if s.Lease.Router.IsValid() {
				l.Gateway = s.Lease.Router.String()
			}
		}
		rep.Lease = l
	}
	if rep.Iface != "" && g.scan != nil {
		rep.Scan = g.scan(ctx, rep.Iface)
	}
	rep.Probe = g.last
}

// probe runs one round on both links (one round at a time; at most 40 s).
func (g *guestCtl) probe(ctx context.Context) string {
	if !g.probes.TryLock() {
		return "busy"
	}
	defer g.probes.Unlock()
	g.mu.Lock()
	var guestGW netip.Addr
	link := g.cur.Iface()
	if g.dhcp != nil {
		if s := g.dhcp.c.Status(); s.Lease != nil {
			guestGW = s.Lease.Router
		}
	}
	g.mu.Unlock()
	if link == "" || !guestGW.IsValid() {
		return "not_connected"
	}
	ctx, cancel := context.WithTimeout(ctx, guestProbeMax)
	defer cancel()
	guest, lan := g.side(ctx, link), g.side(ctx, g.wired())
	guest.Gateway = guestGW
	rep := probereach.Probe(ctx, guest, lan, g.ping, g.dial, guestProbeN, g.clk.Wall)
	g.mu.Lock()
	g.last = &rep
	g.mu.Unlock()
	g.logf("netd_guest_probe_" + rep.Isolation.Verdict)
	return ""
}

// side reads a link's IPv4 subnet, its default gateway and the hosts the kernel has seen on it.
func (g *guestCtl) side(ctx context.Context, link string) probereach.Side {
	s := probereach.Side{Link: link}
	if link == "" {
		return s
	}
	ifi, err := net.InterfaceByName(link)
	if err != nil {
		return s
	}
	idx := int32(ifi.Index) // #nosec G115 -- an interface index
	if addrs, err := g.k.Addrs(ctx, afInet); err == nil {
		for _, a := range addrs {
			if a.Link == idx && a.Prefix.Addr().Is4() {
				s.Subnet = a.Prefix.Masked()
				break
			}
		}
	}
	if routes, err := g.k.Routes(ctx, afInet, rtnl.TableMain); err == nil {
		for _, r := range routes {
			if r.Default() && r.Link == idx && r.Gateway.IsValid() {
				s.Gateway = r.Gateway
				break
			}
		}
	}
	if ns, err := g.k.Neighbours(ctx, afInet); err == nil {
		for _, n := range ns {
			if n.Link == idx && n.HasLL && n.IP.Is4() && !slices.Contains(s.Hosts, n.IP) && len(s.Hosts) < 8 {
				s.Hosts = append(s.Hosts, n.IP)
			}
		}
	}
	return s
}

// guestKernel is what the probe reads of the kernel (rtnl.Backend; a fake in tests).
type guestKernel interface {
	neighReader
	Routes(ctx context.Context, family uint8, table uint32) ([]rtnl.Route, error)
}

// guestHost applies the guest lease: the address and a default route with the guest metric, so
// the wired uplink stays the box's route and the guest link is used only when a socket is pinned
// to it.
type guestHost struct {
	w      WANWriter
	idx    int32
	metric uint32
}

func (h guestHost) route(l dhcpc.Lease) rtnl.Route {
	return rtnl.Route{Dst: netip.PrefixFrom(netip.IPv4Unspecified(), 0), Gateway: l.Router, Link: h.idx, Table: rtnl.TableMain,
		Metric: h.metric}
}

func (h guestHost) Bind(ctx context.Context, l dhcpc.Lease, rem time.Duration) error {
	if err := (wanHost{w: h.w, idx: h.idx}).bindAddr(ctx, l, rem); err != nil {
		return err
	}
	if l.Router.IsValid() {
		return h.w.RouteReplace(ctx, h.route(l))
	}
	return nil
}

func (h guestHost) Drop(ctx context.Context, l dhcpc.Lease) {
	if !l.Addr.IsValid() {
		return
	}
	if l.Router.IsValid() {
		_ = h.w.RouteDelete(ctx, h.route(l), false)
	}
	_ = h.w.AddrDel(ctx, h.idx, l.Addr)
}

// guestVerb answers a guest verb.
func (s *Server) guestVerb(line []byte) []byte {
	var r WifiRequest
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if s.Guest == nil || d.Decode(&r) != nil || d.More() || !isGuestOp(r.Op) {
		return []byte(`{"refused":"bad_request"}`)
	}
	ctx, cancel := s.Clock.WithTimeout(context.Background(), guestProbeMax+wifiOpBound)
	defer cancel()
	b, _ := json.Marshal(s.Guest(ctx, r)) // plain types
	return b
}

func isGuestOp(op string) bool {
	return slices.Contains([]string{OpGuestStatus, OpGuestScan, OpGuestConnect, OpGuestDisconnect, OpGuestJoin, OpGuestSaved,
		OpGuestActivate, OpGuestDelete, OpGuestProbe}, op)
}

// CallGuest sends one guest verb and reads netd's answer.
func CallGuest(ctx context.Context, dial Dial, clk clock.Clock, r WifiRequest) (GuestReply, error) {
	c, err := dial(ctx)
	if err != nil {
		return GuestReply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(guestProbeMax + wifiOpBound + ioBound))
	b, _ := json.Marshal(r) // #nosec G117 -- the passphrase goes to netd's root-only socket, the purpose of the call
	if _, err := c.Write(append(b, '\n')); err != nil {
		return GuestReply{}, err
	}
	var a struct {
		GuestReply
		Refused string `json:"refused"`
	}
	if err := json.NewDecoder(c).Decode(&a); err != nil {
		return GuestReply{}, err
	}
	if a.Refused != "" {
		return GuestReply{}, ErrRefused
	}
	return a.GuestReply, nil
}

// guestPlan reads [guest_wifi], the regulatory domain and the [wifi] manage interface.
func (n *netCtl) guestPlan() (wifi.GuestPlan, error) {
	gs, c1 := speedconf.SectionValues(n.root, "guest_wifi", wifi.KeysGuest)
	ws, c2 := speedconf.SectionValues(n.root, "wifi", wifi.KeysWifi)
	for _, c := range []string{c1, c2} {
		if c != "" {
			return wifi.GuestPlan{}, fmt.Errorf("settings: %s", c)
		}
	}
	nv, _, err := netValues(n.root, n.store, []string{"wifi_country_code"})
	if err != nil {
		return wifi.GuestPlan{}, err
	}
	return wifi.LoadGuest(gs, nv, ws["manage"], os.DirFS("/"))
}

// scanOf is the kernel's scan list of iface.
func scanOf(ctx context.Context, iface string) []nl80211.BSS {
	for _, x := range ReadWifi(ctx).Ifaces {
		if x.Name == iface {
			return x.Scan
		}
	}
	return nil
}

// newGuest is the system's receiver.
func newGuest(n *netCtl, k kernel, wired func() string, clk clock.Clock, logf func(string)) *guestCtl {
	idx := func(name string) (int, error) {
		ifi, err := net.InterfaceByName(name)
		if err != nil {
			return 0, err
		}
		return ifi.Index, nil
	}
	st := wifi.New(wifi.Paths{Dir: GuestDir, Root: "/", Binary: wpaBinary()}, clk, nil, idx)
	return &guestCtl{st: st, plan: n.guestPlan, saved: &savedStore{file: GuestSavedFile}, w: k.Backend, k: k.Backend,
		open: func(link string) (dhcpc.Conn, error) { return dhcpc.Open(link) }, wired: wired, scan: scanOf,
		ping: probereach.Ping, dial: probereach.Dial, clk: clk, logf: logf}
}
