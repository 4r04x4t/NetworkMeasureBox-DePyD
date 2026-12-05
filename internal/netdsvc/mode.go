//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpc"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/netd/pppoe"
	wanplan "nmb/internal/netd/wan"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
)

// Verbs of the mode (brief N-03 7.3), sent as one JSON line.
const (
	OpModeSet     = "mode.set"
	OpModeConfirm = "mode.confirm"
)

// Codes of the applier and the verbs (brief N-03 7.9).
const (
	CodeLinkMissing = "link_missing"
	CodeUnsupported = "unsupported"
	CodeGuard       = "guard_unverified"
	CodeNoMode      = "no_mode"
	CodeBusy        = "busy"
	CodeAddrFailed  = "address_failed"
)

// ModeRequest is a verb of the mode.
type ModeRequest struct {
	Op        string `json:"op"`
	Mode      string `json:"mode,omitempty"`
	LAN       string `json:"lan,omitempty"`
	WAN       string `json:"wan,omitempty"`
	DMZ       string `json:"dmz,omitempty"`
	ChangeID  string `json:"change_id"`
	DeadlineS int    `json:"deadline_s,omitempty"`
}

// ModeReply answers a verb.
type ModeReply struct {
	Applied   bool   `json:"applied"`
	Code      string `json:"reason,omitempty"`
	ConfirmBy int64  `json:"confirm_by_ts,omitempty"`
}

// NetWriter is the rtnl backend: the checkpoint of NMB's routes, rules and addresses, and the
// LAN address (protocol 229).
type NetWriter interface {
	Checkpoint(ctx context.Context) (rtnl.Checkpoint, error)
	Rollback(ctx context.Context, cp rtnl.Checkpoint) error
	AddrAdd(ctx context.Context, index int32, p netip.Prefix) error
	AddrDel(ctx context.Context, index int32, p netip.Prefix) error
}

// ModeCtl is the mode part of the loop: the switcher, its applier and the verbs' queue.
type ModeCtl struct {
	sw        *mode.Switcher
	ap        *applier
	stateFile string
	calls     chan modeCall
	net       *netCtl
	auto      *autoCtl                 // nil: no auto mode
	sysRead   func(path string) []byte // the ports' sysfs speed (wired.go)
	portNames portNames                // the wired ports (wired.go)
	classNet  string                   // the sysfs class folder of the USB uplink (usbup.go; "": none)
	share     ShareView                // the Wi-Fi share's last look (share.go)
	shareLast clock.Mono
	// shareTicked: shareLast is set.
	shareTicked bool
	// shareLAN: router mode is being built or runs for the share (its own LAN address).
	shareLAN bool
	basePlan func() (lan.Config, error) // the [network] LAN plan (WithLAN)
	// topoK, topoHeld, topo and topoFile are LAN passthrough and aggregation (topo.go).
	topoK    TopoKernel
	topoHeld func(port string, index int32) string
	topo     *topoRun
	topoFile string
}

type modeCall struct {
	req    ModeRequest
	reply  chan ModeReply
	net    *NetRequest // a settings verb (netcfg.go) instead of req
	nreply chan NetReply
}

// NewModeCtl makes the mode part over the firewall controller. stateFile keeps the running
// mode across restarts ("": not kept); the pending record is store's.
func NewModeCtl(fw *firewall.Controller, k Kernel, cp NetWriter, store mode.Store, stateFile string, wall func() int64, logf func(string, ...any)) *ModeCtl {
	ap := &applier{fw: fw, k: k, cp: cp}
	m := &ModeCtl{ap: ap, stateFile: stateFile, calls: make(chan modeCall), sysRead: readSmall, portNames: wiredPorts,
		sw: &mode.Switcher{Applier: ap, Store: store, Wall: wall, Logf: logf}}
	ap.external = m.isWiFiLink
	return m
}

// Call hands a verb to the loop and waits for its answer.
func (m *ModeCtl) Call(ctx context.Context, r ModeRequest) ModeReply {
	c := modeCall{req: r, reply: make(chan ModeReply, 1)}
	select {
	case m.calls <- c:
	case <-ctx.Done():
		return ModeReply{Code: CodeBusy}
	}
	select {
	case a := <-c.reply:
		return a
	case <-ctx.Done():
		return ModeReply{Code: CodeBusy}
	}
}

// WithLAN gives router mode its LAN plan (the address; nil: the LAN is left as it is).
func (m *ModeCtl) WithLAN(plan func() (lan.Config, error)) *ModeCtl {
	m.basePlan, m.ap.plan = plan, nil
	if plan != nil {
		m.ap.plan = m.lanPlan // the Wi-Fi share's own address while router mode is its (share.go)
	}
	return m
}

// saved is the running mode across restarts, with the router's last links and the LAN address
// NMB set (so that leaving router mode after a restart still removes it).
type saved struct {
	Mode   string                `json:"mode"`
	Router *firewall.RouterLinks `json:"router,omitempty"`
	LAN    *ownAddr              `json:"lan_addr,omitempty"`
	WANMAC *macRecord            `json:"wan_mac,omitempty"`
	AP     *ownAddr              `json:"ap_addr,omitempty"`
	Share  bool                  `json:"wifi_share,omitempty"` // router mode is the Wi-Fi share's (share.go)
}

// start converges on the saved mode, then lets the switcher revert a change left pending.
func (m *ModeCtl) start(ctx context.Context) {
	undone := ""
	if m.net != nil {
		undone = m.net.restoreAtStart()
	}
	sv := m.load()
	if mode.Valid(undone) { // a change of network.mode nobody confirmed: its mode is undone too
		sv.Mode = undone
	}
	m.restoreSaved(sv)
	running := link.ModeStandalone
	if sv.Mode == link.ModeRouter && m.ap.Apply(ctx, link.ModeRouter) == nil {
		running = link.ModeRouter
	} else {
		_ = m.ap.Apply(ctx, link.ModeStandalone)
	}
	m.sw.Start(ctx, running)
	if code := m.applyChoice(ctx); code != "" {
		m.net.logf("netd mode: network.mode not applied at start: %s", code)
	}
	m.save()
}

// restoreSaved takes back the saved router links, addresses and Wi-Fi share that hold their form.
func (m *ModeCtl) restoreSaved(sv saved) {
	if sv.Router != nil && sv.Router.Valid() { // also kept outside router mode, for a revert to it
		m.ap.last = sv.Router
	}
	if sv.LAN != nil && sv.LAN.Prefix.IsValid() && nft.ValidName(sv.LAN.Link) {
		m.ap.lan = sv.LAN
	}
	if sv.WANMAC != nil && nft.ValidName(sv.WANMAC.Link) {
		m.ap.wanMAC = sv.WANMAC
	}
	if sv.AP != nil && sv.AP.Prefix.IsValid() && nft.ValidName(sv.AP.Link) {
		m.ap.apAddr = sv.AP
	}
	if sv.Share {
		m.share.State, m.shareLAN = ShareActive, true // the next look keeps or ends it
		if sv.Router != nil {
			m.share.WiFi = sv.Router.WAN
		}
	}
}

func (m *ModeCtl) handle(ctx context.Context, c modeCall, now clock.Mono) ModeReply {
	if c.net != nil {
		c.nreply <- m.netCall(ctx, *c.net, now)
		return ModeReply{}
	}
	if m.net != nil && m.net.pending != nil && c.req.Op == OpModeSet {
		return ModeReply{Code: mode.CodePending} // a settings change waits for its confirm
	}
	if code := m.modeSetRefusal(c.req); code != "" {
		return ModeReply{Code: code}
	}
	a := m.do(ctx, c.req, now)
	m.save()
	return a
}

// tick reverts a change whose confirm time ran out.
func (m *ModeCtl) tick(ctx context.Context, now clock.Mono) {
	m.netTick(ctx, now)
	m.autoTick(ctx, now)
	m.shareTick(ctx, now)
	m.topoSync(ctx, now)
	before := m.sw.Active()
	m.sw.Tick(ctx, now)
	if m.sw.Active() != before {
		m.save()
	}
}

func (m *ModeCtl) do(ctx context.Context, r ModeRequest, now clock.Mono) ModeReply {
	if r.Op == OpModeConfirm {
		if err := m.sw.Confirm(r.ChangeID); err != nil {
			return ModeReply{Code: err.Error()}
		}
		return ModeReply{Applied: true}
	}
	if r.Mode == link.ModeRouter {
		rl := firewall.RouterLinks{LAN: r.LAN, WAN: r.WAN, DMZ: r.DMZ}
		if m.ap.wanPlan != nil && m.ap.wanPPP != nil {
			if cfg, err := m.ap.wanPlan(); err == nil && cfg.Proto == wanplan.PPPoE {
				rl.PPP = pppoe.LinkName
			}
		}
		if !rl.Valid() {
			return ModeReply{Code: mode.CodeInvalid}
		}
		m.ap.next = &rl
		m.shareLAN = false // the owner's router mode, not the share's
		defer func() { m.ap.next = nil }()
	} else if r.LAN != "" || r.WAN != "" || r.DMZ != "" {
		return ModeReply{Code: mode.CodeInvalid}
	}
	res := m.sw.Request(ctx, mode.Request{Mode: r.Mode, Channel: "cli", ChangeID: r.ChangeID, Deadline: time.Duration(r.DeadlineS) * time.Second}, now)
	return ModeReply{Applied: res.Applied, Code: res.Code, ConfirmBy: res.ConfirmBy}
}

func (m *ModeCtl) load() saved {
	var sv saved
	if m.stateFile == "" {
		return sv
	}
	b, err := readBounded(m.stateFile, 4096)
	if err != nil || json.Unmarshal(b, &sv) != nil || !mode.Valid(sv.Mode) {
		return saved{Mode: link.ModeStandalone}
	}
	return sv
}

func (m *ModeCtl) save() {
	if m.stateFile == "" {
		return
	}
	sv := saved{Mode: m.sw.Active(), Router: m.ap.last, LAN: m.ap.lan, WANMAC: m.ap.wanMAC, AP: m.ap.apAddr,
		Share: m.share.State == ShareActive && m.shareOwned()}
	b, _ := json.Marshal(sv) // plain types
	tmp := m.stateFile + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, m.stateFile)
	}
}

// applier builds a mode out of the firewall's router model and forwarding (N-03 3.3 steps 1
// and 12); addresses, the LAN bridge and DHCP are the owner's until N-05 and N-07.
type applier struct {
	fw         *firewall.Controller
	k          Kernel
	cp         NetWriter
	plan       func() (lan.Config, error)
	next, last *firewall.RouterLinks
	cur        *firewall.RouterLinks
	lan        *ownAddr
	newDHCP    NewDHCP
	dns        func() []netip.Addr
	dhcp       *dhcpRun
	lanFile    string // the published LAN for the DNS forwarder ("" : none)
	clk        clock.Clock
	wanPlan    func() (wanplan.Config, error)
	wanW       WANWriter
	wanOpen    OpenDHCP
	wanLease   string
	wanProbe   func(link string, mac [6]byte) dhcpc.Prober
	wanPPP     *PPPoEParts
	wanLog     func(string)
	wan        *wanRun
	wanMAC     *macRecord              // the WAN link whose address NMB set (wanmac.go)
	dnsPlan    func() (DNSPlan, error) // the forwarder's upstream choice, published in lanFile
	apLink     func() string           // the access point's interface while planned (apseg.go)
	newAPDHCP  NewDHCP
	apAddr     *ownAddr
	apDHCP     *dhcpRun
	vpnSegs    []segment              // the VPN segments last published (vpnseg.go)
	external   func(link string) bool // a WAN whose address is another program's (the Wi-Fi share)
}

// ownAddr is the LAN address NMB added.
type ownAddr struct {
	Link   string       `json:"link"`
	Prefix netip.Prefix `json:"prefix"`
}

type checkpoint struct {
	rt     rtnl.Checkpoint
	router *firewall.RouterLinks
	lan    *ownAddr
	ap     *ownAddr
}

func (a *applier) Checkpoint(ctx context.Context) (any, error) {
	cp := checkpoint{router: a.cur, lan: a.lan, ap: a.apAddr}
	if a.cp != nil {
		rt, err := a.cp.Checkpoint(ctx)
		if err != nil {
			return nil, err
		}
		cp.rt = rt
	}
	return cp, nil
}

func (a *applier) Rollback(ctx context.Context, saved any) error {
	cp, ok := saved.(checkpoint)
	if !ok {
		return errors.New("checkpoint")
	}
	a.stopDHCP()
	a.stopAPDHCP()
	a.stopWAN(ctx)
	if a.cp != nil {
		if err := a.cp.Rollback(ctx, cp.rt); err != nil {
			return err
		}
	}
	a.lan, a.apAddr = cp.lan, cp.ap
	a.setRouter(ctx, cp.router)
	a.publish()
	return nil
}

func (a *applier) Apply(ctx context.Context, m string) error {
	defer a.publish()
	switch m {
	case link.ModeStandalone:
		a.stopDHCP()
		a.dropAP(ctx)
		a.stopWAN(ctx)
		a.restoreMAC(ctx)
		a.setRouter(ctx, nil)
		return a.dropLAN(ctx)
	case link.ModeRouter:
		return a.router(ctx)
	}
	return errors.New(CodeUnsupported)
}

func (a *applier) router(ctx context.Context) error {
	rl := a.next
	if rl == nil {
		rl = a.last
	}
	s := a.k.Current()
	if rl == nil || s == nil || !hasLink(s, rl.LAN) || !hasLink(s, rl.WAN) || (rl.DMZ != "" && !hasLink(s, rl.DMZ)) {
		return errors.New(CodeLinkMissing)
	}
	if err := a.ensureLAN(ctx, s, rl.LAN); err != nil {
		return err
	}
	full := a.withAP(s, rl) // the router's links with the access point
	a.setRouter(ctx, full)
	st := a.fw.Status()
	if st.State != firewall.StateVerified || (a.fw.Forward != nil && !st.Forwarding) {
		return errors.New(CodeGuard)
	}
	a.last = rl
	if a.external == nil || !a.external(rl.WAN) {
		a.startWAN(ctx, s, rl.WAN)
	} else {
		a.stopWAN(ctx) // the station keeps the Wi-Fi link's address, route and MAC
	}
	a.startDHCP(s, rl.LAN)
	a.ensureAP(ctx, s, full)
	return nil
}

func (a *applier) setRouter(ctx context.Context, rl *firewall.RouterLinks) {
	a.fw.SetRouter(rl)
	a.cur = rl
	if s := a.k.Current(); s != nil {
		a.fw.Step(ctx, s)
	}
}

// ensureLAN puts the plan's address on the LAN link (protocol 229) and removes an earlier one
// of NMB's that differs. An equal address another program set is used, never taken over.
func (a *applier) ensureLAN(ctx context.Context, s *rtnl.Snapshot, name string) error {
	if a.plan == nil || a.cp == nil {
		return nil
	}
	cfg, err := a.plan()
	if err != nil {
		return errors.New(mode.CodeInvalid)
	}
	want := ownAddr{Link: name, Prefix: cfg.Addr}
	idx := linkIndex(s, name)
	proto, found := addrOn(s, idx, cfg.Addr)
	if a.lan == nil || *a.lan != want {
		if err := a.dropLAN(ctx); err != nil {
			return err
		}
	}
	if found {
		a.lan = nil
		if proto == rtnl.ProtoNMB {
			a.lan = &want
		}
		return nil
	}
	if err := a.cp.AddrAdd(ctx, idx, cfg.Addr); err != nil {
		return errors.New(CodeAddrFailed)
	}
	a.lan = &want
	return nil
}

// dropLAN removes the LAN address NMB added; one already gone is fine.
func (a *applier) dropLAN(ctx context.Context) error {
	if a.lan == nil || a.cp == nil {
		return nil
	}
	if s := a.k.Current(); s != nil {
		if idx := linkIndex(s, a.lan.Link); idx != 0 {
			err := a.cp.AddrDel(ctx, idx, a.lan.Prefix)
			var pe *platform.Error
			if err != nil && !(errors.As(err, &pe) && pe.Code == "not_found") {
				return errors.New(CodeAddrFailed)
			}
		}
	}
	a.lan = nil
	return nil
}

func linkIndex(s *rtnl.Snapshot, name string) int32 {
	for _, l := range s.Links {
		if l.Name == name {
			return l.Index
		}
	}
	return 0
}

func addrOn(s *rtnl.Snapshot, idx int32, p netip.Prefix) (uint8, bool) {
	for _, x := range s.Addrs {
		if x.Link == idx && x.Prefix == p {
			return x.Proto, true
		}
	}
	return 0, false
}

func hasLink(s *rtnl.Snapshot, name string) bool {
	for _, l := range s.Links {
		if l.Name == name && l.Index != 0 {
			return true
		}
	}
	return false
}

// readBounded reads netd's own small state file; a link or an oversize is an error.
func readBounded(p string, most int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- netd's own state folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(b)) > most {
		err = errors.New("state file too large")
	}
	return b, err
}
