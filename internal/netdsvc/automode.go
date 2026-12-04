//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/automode"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/pppoe"
	wanplan "nmb/internal/netd/wan"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// network.mode (package MODE-AUTO): auto, standalone or router. The key is one of the web's
// settings, so a change of it is timed like the line settings (300 s, then undone). Unset means
// manual: the mode the owner last switched to stays, so an upgrade never turns auto mode on.
const (
	ChoiceAuto       = "auto"
	ChoiceStandalone = "standalone"
	ChoiceRouter     = "router"
	ChoiceManual     = "manual"

	CodeAutoOn        = "auto_mode_on"    // mode.set while network.mode = auto
	CodeModeBySetting = "mode_by_setting" // mode.set against network.mode
	CodeNoLANLink     = "no_lan_link"     // router mode has no link to serve
	CodeNoWANLink     = "no_wan_link"     // no WAN port is known

	// AutoEvery is how often auto mode looks at the WAN port.
	AutoEvery = 5 * time.Second
	// internetWait bounds one internet check.
	internetWait = 2 * time.Second
)

// ModeKeys are the web's keys of the mode choice.
var ModeKeys = []string{"mode"}

var modeChoices = []string{ChoiceAuto, ChoiceStandalone, ChoiceRouter}

// modeChoice reads network.mode: root's file may still say mode_a (Python's router mode);
// anything else unknown, and mode_b (bridge, not built), is manual.
func modeChoice(v string) string {
	switch v {
	case ChoiceAuto, ChoiceStandalone, ChoiceRouter:
		return v
	case "mode_a":
		return ChoiceRouter
	}
	return ChoiceManual
}

// ChoiceView is network.mode in the status; in auto the decision's reason.
type ChoiceView struct {
	Choice string `json:"choice"`
	Reason string `json:"reason,omitempty"`
	WaitS  int64  `json:"wait_s,omitempty"`
	Uplink string `json:"uplink,omitempty"`
	Code   string `json:"code,omitempty"` // the last switch's refusal
}

// AutoProbe is auto mode's outside parts: the DHCP probe, PPPoE discovery and the internet check
// on the WAN port (sockets in nmb-netd, fakes in the tests).
type AutoProbe struct {
	Offer    func(ctx context.Context, link string, mac [6]byte, self netip.Addr) (bool, error)
	PADO     func(ctx context.Context, link, service string) bool
	Internet func(ctx context.Context, src netip.Addr) bool
}

// autoIn is what the loop knows when it asks for an observation.
type autoIn struct {
	obs     automode.Obs
	mac     [6]byte
	src     netip.Addr // the WAN port's IPv4 address (invalid: none)
	self    netip.Addr // the box's own LAN address: its own DHCP server is not a router
	service string
	current string
}

// autoCtl is auto mode in the mode part. The loop's goroutine owns everything but the probe
// state, which only the one observation running at a time touches.
type autoCtl struct {
	probe    AutoProbe
	clk      clock.Clock
	eng      automode.Engine
	results  chan automode.Obs
	busy     bool
	view     ChoiceView
	uplink   string
	wanSeen  string // the measuring link, the WAN port when nothing names it
	ticked   bool
	lastTick clock.Mono

	ps probeState
}

type probeState struct {
	asked, padoAsked     bool
	lastOffer, lastPADO  clock.Mono
	offer, pado, carrier bool
}

// WithAuto gives the mode part auto mode.
func (m *ModeCtl) WithAuto(p AutoProbe, clk clock.Clock) *ModeCtl {
	m.auto = &autoCtl{probe: p, clk: clk, results: make(chan automode.Obs, 1)}
	return m
}

func (m *ModeCtl) choice() string {
	if m.net == nil {
		return ChoiceManual
	}
	raw, _, err := netValues(m.net.root, m.net.store, ModeKeys)
	if err != nil {
		return ChoiceManual
	}
	return modeChoice(raw["mode"])
}

// autoResults is the channel of finished observations (nil without auto mode).
func (m *ModeCtl) autoResults() chan automode.Obs {
	if m == nil || m.auto == nil {
		return nil
	}
	return m.auto.results
}

// modeSetRefusal keeps a person's mode.set from fighting network.mode.
func (m *ModeCtl) modeSetRefusal(r ModeRequest) string {
	switch c := m.choice(); {
	case r.Op != OpModeSet || c == ChoiceManual:
		return ""
	case c == ChoiceAuto:
		return CodeAutoOn
	case c != r.Mode:
		return CodeModeBySetting
	}
	return ""
}

// applyChoice enters the mode network.mode names (auto: the next observation decides).
func (m *ModeCtl) applyChoice(ctx context.Context) string {
	switch c := m.choice(); c {
	case ChoiceStandalone, ChoiceRouter:
		return m.enter(ctx, c, mode.ReasonSetting)
	case ChoiceAuto:
		if m.auto != nil {
			m.auto.eng = automode.Engine{} // a fresh start: the router has to be missing for the full time
		}
	}
	return ""
}

// enter applies target; router mode with the links it can find.
func (m *ModeCtl) enter(ctx context.Context, target, reason string) string {
	if target == link.ModeRouter {
		rl, code := m.routerLinks()
		if code != "" {
			return code
		}
		m.ap.next = rl
		defer func() { m.ap.next = nil }()
		if m.sw.Active() == link.ModeRouter { // the uplink may have changed
			if err := m.ap.Apply(ctx, link.ModeRouter); err != nil {
				return err.Error()
			}
			return ""
		}
	}
	return m.sw.Enter(ctx, target, reason)
}

// routerLinks are the links router mode uses without the owner naming them: the last ones the
// owner switched to, else the WAN port and the first other wired port (else the access point).
func (m *ModeCtl) routerLinks() (*firewall.RouterLinks, string) {
	if m.ap.k == nil {
		return nil, CodeLinkMissing
	}
	s := m.ap.k.Current()
	if s == nil {
		return nil, CodeLinkMissing
	}
	wan := m.wanLink(s)
	if m.auto != nil && m.auto.uplink == automode.UplinkUSB {
		if u := usbLink(s); u != "" {
			wan = u
		}
	}
	if wan == "" {
		return nil, CodeNoWANLink
	}
	rl := firewall.RouterLinks{WAN: wan, LAN: m.lanLink(s, wan)}
	if rl.LAN == "" {
		return nil, CodeNoLANLink
	}
	if m.ap.wanPlan != nil && m.ap.wanPPP != nil {
		if cfg, err := m.ap.wanPlan(); err == nil && cfg.Proto == wanplan.PPPoE {
			rl.PPP = pppoe.LinkName
		}
	}
	if !rl.Valid() {
		return nil, mode.CodeInvalid
	}
	return &rl, ""
}

// wanLink is the WAN port: network.wan_interface, else the one router mode used, else the
// measuring link auto mode last looked at.
func (m *ModeCtl) wanLink(s *rtnl.Snapshot) string {
	if m.net != nil {
		if c, err := m.net.uplinkPlan(); err == nil && c.Primary != "" && hasLink(s, c.Primary) {
			return c.Primary
		}
	}
	for _, rl := range []*firewall.RouterLinks{m.ap.cur, m.ap.last} {
		if rl != nil && hasLink(s, rl.WAN) && !isUSB(rl.WAN) {
			return rl.WAN
		}
	}
	if m.auto != nil && hasLink(s, m.auto.wanSeen) {
		return m.auto.wanSeen
	}
	return ""
}

func (m *ModeCtl) lanLink(s *rtnl.Snapshot, wan string) string {
	if l := m.ap.last; l != nil && l.LAN != wan && hasLink(s, l.LAN) {
		return l.LAN
	}
	for _, p := range wiredPorts(s) {
		if p != wan {
			return p
		}
	}
	if m.ap.apLink != nil {
		if ap := m.ap.apLink(); ap != wan && hasLink(s, ap) {
			return ap
		}
	}
	return ""
}

// wanPlanAuto is router mode's WAN plan: auto mode's uplink (PPPoE dialled, USB by DHCP)
// overrides network.wan_proto.
func (m *ModeCtl) wanPlanAuto() (wanplan.Config, error) {
	proto := ""
	if m.auto != nil && m.choice() == ChoiceAuto {
		switch m.auto.uplink {
		case automode.UplinkPPPoE:
			proto = wanplan.PPPoE
		case automode.UplinkUSB:
			proto = wanplan.DHCP
		}
	}
	return m.net.wanPlanAs(proto)
}

// wanPlanAs is the WAN plan with wan_proto set to proto ("": as configured).
func (n *netCtl) wanPlanAs(proto string) (wanplan.Config, error) {
	raw, _, err := netValues(n.root, n.store, wanplan.Keys)
	if err != nil {
		return wanplan.Config{}, err
	}
	if proto != "" {
		raw["wan_proto"] = proto
	}
	return wanplan.Load(raw)
}

// autoTick starts an observation every AutoEvery (the loop's confirm tick calls it).
func (m *ModeCtl) autoTick(ctx context.Context, now clock.Mono) {
	a := m.auto
	if a == nil || (a.ticked && now.Sub(a.lastTick) < AutoEvery) {
		return
	}
	a.ticked, a.lastTick = true, now
	m.autoObserve(ctx)
}

// autoObserve starts one observation of the WAN port when auto mode is on and none runs.
func (m *ModeCtl) autoObserve(ctx context.Context) {
	a := m.auto
	if a == nil || a.busy || m.choice() != ChoiceAuto || m.ap.k == nil {
		return
	}
	s := m.ap.k.Current()
	if s == nil {
		return
	}
	in := m.autoInput(s)
	a.busy = true
	go func() {
		o := a.observe(ctx, in)
		select {
		case a.results <- o:
		case <-ctx.Done():
		}
	}()
}

// autoInput reads the snapshot: carrier, lease and the links; the settings: the PPPoE login.
func (m *ModeCtl) autoInput(s *rtnl.Snapshot) autoIn {
	wan := m.wanLink(s)
	in := autoIn{current: m.sw.Active(), obs: automode.Obs{WAN: wan, Wired: wiredPorts(s), USB: usbLink(s) != ""}}
	if m.ap.lan != nil {
		in.self = m.ap.lan.Prefix.Addr()
	}
	if m.net != nil {
		raw, _, err := netValues(m.net.root, m.net.store, []string{"pppoe_user", "pppoe_password", "pppoe_service_name"})
		in.obs.PPPoELogin = err == nil && raw["pppoe_user"] != "" && raw["pppoe_password"] != ""
		in.service = raw["pppoe_service_name"]
	}
	idx := linkIndex(s, wan)
	if idx == 0 {
		return in
	}
	ln := s.Links[idx]
	in.obs.Carrier = ln.Carrier
	copy(in.mac[:], ln.MAC)
	in.src = wanAddr(s, idx)
	// In router mode the WAN's own lease (a modem's DHCP) is the box's uplink, not a router
	// in front of it; a DHCP answer still brings standalone back (Python mode_a).
	in.obs.Lease = in.current != link.ModeRouter && in.src.IsValid() && defaultThrough(s, idx)
	return in
}

// observe runs the probes that are due (on its own goroutine; one at a time).
func (a *autoCtl) observe(ctx context.Context, in autoIn) automode.Obs {
	o, ps := in.obs, &a.ps
	now := a.clk.Mono()
	plugged := o.Carrier && !ps.carrier
	ps.carrier = o.Carrier
	if !o.Carrier || o.Lease {
		ps.offer = false
	} else if automode.ProbeDue(now, ps.lastOffer, !ps.asked, plugged, o.Carrier, o.Lease) && a.probe.Offer != nil {
		ps.asked, ps.lastOffer = true, now
		pctx, stop := context.WithTimeout(ctx, automode.ProbeEvery/2)
		got, err := a.probe.Offer(pctx, o.WAN, in.mac, in.self)
		stop()
		ps.offer = err == nil && got // an error is no answer; a lease or a later probe corrects it
	}
	o.Offer = ps.offer
	if in.src.IsValid() && a.probe.Internet != nil {
		ictx, stop := context.WithTimeout(ctx, internetWait)
		o.Internet = a.probe.Internet(ictx, in.src)
		stop()
	}
	if !o.Carrier {
		ps.pado, ps.padoAsked = false, false
	}
	running := in.current == link.ModeRouter && ps.pado // a session runs: no discovery beside it
	if !running && automode.PPPoEDue(now, ps.lastPADO, !ps.padoAsked, plugged, ps.pado, o) && a.probe.PADO != nil {
		ps.padoAsked, ps.lastPADO = true, now
		ps.pado = a.probe.PADO(ctx, o.WAN, in.service)
	}
	o.PADO = ps.pado
	return o
}

// autoStep decides on a finished observation and applies the decision.
func (m *ModeCtl) autoStep(ctx context.Context, o automode.Obs, now clock.Mono) {
	a := m.auto
	a.busy = false
	if m.choice() != ChoiceAuto {
		return
	}
	d := a.eng.Decide(now, m.sw.Active(), o)
	a.view = ChoiceView{Choice: ChoiceAuto, Reason: d.Reason, WaitS: d.WaitS, Uplink: d.Uplink}
	if d.Mode == m.sw.Active() && (d.Mode != link.ModeRouter || d.Uplink == a.uplink) {
		return
	}
	prev := a.uplink
	a.uplink = d.Uplink
	if code := m.enter(ctx, d.Mode, mode.ReasonAuto); code != "" {
		a.view.Code = code
		if d.Mode == link.ModeRouter {
			a.uplink = prev
		}
	}
	m.save()
}

// choiceView is the status part of network.mode.
func (m *ModeCtl) choiceView() *ChoiceView {
	c := m.choice()
	if c == ChoiceAuto && m.auto != nil && m.auto.view.Choice == ChoiceAuto {
		v := m.auto.view
		return &v
	}
	return &ChoiceView{Choice: c}
}

// wiredPorts are the physical Ethernet links (no Wi-Fi, no USB tethering).
func wiredPorts(s *rtnl.Snapshot) []string {
	var out []string
	for _, l := range s.Links {
		if l.Kind == "" && l.ARPType == arpEther && l.Name != "" && !isWireless(l.Name) && !isUSB(l.Name) {
			out = append(out, l.Name)
		}
	}
	slices.Sort(out)
	return out
}

// usbLink is a USB tethering link with its carrier (rndis_host, cdc_ether: usb0).
func usbLink(s *rtnl.Snapshot) string {
	var names []string
	for _, l := range s.Links {
		if isUSB(l.Name) && l.Carrier {
			names = append(names, l.Name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

const arpEther = 1

func isWireless(name string) bool { return strings.HasPrefix(name, "wl") }
func isUSB(name string) bool      { return strings.HasPrefix(name, "usb") }

func wanAddr(s *rtnl.Snapshot, idx int32) netip.Addr {
	for _, x := range s.Addrs {
		if x.Link == idx && x.Prefix.Addr().Is4() && !x.Prefix.Addr().IsLinkLocalUnicast() {
			return x.Prefix.Addr()
		}
	}
	return netip.Addr{}
}

func defaultThrough(s *rtnl.Snapshot, idx int32) bool {
	for _, r := range s.Routes {
		if r.Table != rtnl.TableMain || !r.Default() || !r.Dst.Addr().Is4() {
			continue
		}
		if r.Link == idx {
			return true
		}
		for _, h := range r.Hops {
			if h.Link == idx {
				return true
			}
		}
	}
	return false
}
