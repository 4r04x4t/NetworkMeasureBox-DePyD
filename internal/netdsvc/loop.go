//go:build !router

// Package netdsvc is nmb-netd.service, the network daemon of the general build (brief N-01 5.7,
// package N-01 wiring): the one process that holds CAP_NET_ADMIN. It applies the Required and
// Basic tuning at start and per new link, removes NMB's own dead default routes, keeps the
// measuring link and composes the resolver content, all from netlink events (netd/link over
// platform/linux/rtnl and platform/linux/tune). nmbd holds no capability: it reads netd's status
// over /run/nmb-netd/netd.sock and asks it for a mode switch (mode.set, timed, and
// mode.confirm; brief N-03 7.3). Nothing else of the socket changes anything.
package netdsvc

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/netd/uplink"
	"nmb/platform/linux/rtnl"
)

// Kernel is what the loop needs of the rtnl watcher and backend.
type Kernel interface {
	link.RouteWriter
	Current() *rtnl.Snapshot
	Notices() <-chan struct{}
}

// Loop is netd's event loop. Status is safe for concurrent use; the rest runs in Run only.
type Loop struct {
	Kernel   Kernel
	Tuner    link.Tuner
	Resolver link.ResolverWriter // nil: the resolver is composed and reported, never written
	Clock    clock.Clock
	Memory   string // the memory profile after its auto choice
	Logf     func(code string)
	Firewall *firewall.Controller // nil: no firewall (tests of the rest)
	Mode     *ModeCtl             // nil: no mode verbs (needs Firewall)

	// ForwardsFile keeps the port forwards ("": not kept).
	ForwardsFile string
	// Iperf3File keeps whether the iPerf3 server is on (package G3c; "": not kept, refused).
	Iperf3File string
	// Uplinks reads the uplink settings (package G5; nil: no uplink view).
	Uplinks func() (uplink.Config, error)
	// Echo checks an uplink for the WAN failover (package G5b; nil: no failover).
	Echo EchoCheck
	// LAN is router mode's LAN prefix for the forward check (nil: the mode's LAN plan).
	LAN func() netip.Prefix

	vpnOnce  sync.Once
	vpnCh    chan vpnCall
	ovpnOnce sync.Once
	ovpnCh   chan ovpnCall
	fwdOnce  sync.Once
	fwdCh    chan fwdCall

	fo         failover
	reaper     *link.Reaper
	composer   *link.Composer
	known      map[int32]string
	mu         sync.Mutex
	st         Status
	floodAlert bool // the firewall's possible_flood, as last logged (SEC-FLOOD)
	// FloodFile keeps the page's flood settings ("": not kept); nudgeCh asks for a step.
	FloodFile string
	nudgeOnce sync.Once
	nudgeCh   chan struct{}
}

// Status is netd's answer to "status".
type Status struct {
	Tune      TuneState        `json:"tune"`
	Measuring Measuring        `json:"measuring"`
	Dead      []DeadRow        `json:"dead_routes"`
	Removed   uint64           `json:"routes_removed"`
	Resolver  string           `json:"resolver"`
	Events    uint64           `json:"events"`
	Firewall  *firewall.Status `json:"firewall,omitempty"`
	Mode      *mode.Status     `json:"mode,omitempty"`
	Choice    *ChoiceView      `json:"mode_choice,omitempty"` // network.mode (package MODE-AUTO)
	DHCP      *dhcpd.Status    `json:"dhcp_server,omitempty"`
	WAN       *WANStatus       `json:"wan,omitempty"`
	Uplinks   *UplinkView      `json:"uplinks,omitempty"`
	USB       *USBView         `json:"usb_uplink,omitempty"` // package USBUP
	Share     *ShareView       `json:"wifi_share,omitempty"` // package USBUP part 2
}

// UplinkView is the uplinks with the mode of network.wan_mode (package G5). State is ok, or
// config_invalid when the settings do not check (Links is then empty).
type UplinkView struct {
	State string          `json:"state"`
	Mode  string          `json:"wan_mode,omitempty"`
	Links []uplink.Uplink `json:"links"`
	// Failover is the WAN failover's state (absent: no failover check in this netd).
	Failover *FailoverView `json:"failover,omitempty"`
}

// TuneState is the start's tuning result.
type TuneState struct {
	Profile          string   `json:"profile"`
	Changed          int      `json:"changed"`
	Failed           []string `json:"failed"`
	LinkdownFallback bool     `json:"linkdown_fallback"`
}

// Measuring is the measuring link without addresses.
type Measuring struct {
	State     string `json:"state"`
	Link      string `json:"link,omitempty"`
	Class     string `json:"class,omitempty"`
	Reason    string `json:"reason"`
	RouteLink string `json:"route_link,omitempty"`
	HasV4     bool   `json:"has_v4"`
	HasV6     bool   `json:"has_v6"`
}

// DeadRow is one dead default route.
type DeadRow struct {
	Link    string `json:"link"`
	Family  int    `json:"family"`
	Metric  uint32 `json:"metric"`
	Foreign bool   `json:"foreign"`
	Removed bool   `json:"removed"`
}

func (l *Loop) log(code string) {
	if l.Logf != nil {
		l.Logf(code)
	}
}

// Status is the newest status.
func (l *Loop) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.st
	s.Dead = append([]DeadRow{}, l.st.Dead...)
	s.Tune.Failed = append([]string{}, l.st.Tune.Failed...)
	if l.st.Firewall != nil {
		fw := *l.st.Firewall
		s.Firewall = &fw
	}
	if l.st.Mode != nil {
		md := *l.st.Mode
		s.Mode = &md
	}
	if l.st.DHCP != nil {
		d := *l.st.DHCP
		d.Foreign = append([]string(nil), l.st.DHCP.Foreign...)
		d.List = append([]dhcpd.LeaseView(nil), l.st.DHCP.List...)
		s.DHCP = &d
	}
	if l.st.WAN != nil {
		w := *l.st.WAN
		s.WAN = &w
	}
	if l.st.Choice != nil {
		c := *l.st.Choice
		s.Choice = &c
	}
	return s
}

// startTune applies the tuning, records it in the status and sets up the route reaper.
func (l *Loop) startTune() {
	applied, fallback := link.StartTune(l.Tuner, l.Memory)
	ts := TuneState{Profile: l.Memory, Changed: len(applied.Changed), Failed: []string{}, LinkdownFallback: fallback}
	for _, f := range applied.Failed {
		ts.Failed = append(ts.Failed, f.Name.String()+":"+f.Code)
	}
	l.mu.Lock()
	l.st.Tune = ts
	l.mu.Unlock()
	l.reaper = link.NewReaper(nil) // no link role is NMB's before N-03: foreign routes are reported only
	l.reaper.Linkdown = fallback
}

// Run tunes, then handles every snapshot until ctx ends.
func (l *Loop) Run(ctx context.Context) {
	l.startTune()
	l.composer = &link.Composer{W: l.Resolver}
	l.known = map[int32]string{}
	tick := l.Clock.NewTicker(Backstop)
	defer tick.Stop()
	confirm := l.Clock.NewTicker(ConfirmCheck)
	defer confirm.Stop()
	l.loadForwards()
	l.fo.results = make(chan health, 1)
	notices := l.Kernel.Notices() // once, before the first Current: a change in between is not lost
	var calls chan modeCall
	if l.Mode != nil && l.Firewall != nil {
		calls = l.Mode.calls
		l.Mode.start(ctx)
	}
	step := true
	for {
		if step {
			if s := l.Kernel.Current(); s != nil {
				l.step(ctx, s)
			}
			l.modeStatus()
		}
		var ok bool
		step, ok = l.wait(ctx, notices, tick, confirm, calls)
		if !ok {
			return
		}
	}
}

// wait handles one event: a kernel notice, a timer, or a call; step says whether the loop
// needs a full state/firewall step, ok is false when ctx ended.
func (l *Loop) wait(ctx context.Context, notices <-chan struct{}, tick, confirm clock.Ticker, calls chan modeCall) (step, ok bool) {
	select {
	case <-ctx.Done():
		return false, false
	case <-notices:
	case <-tick.C(): // the firewall's verify backstop and a change of [firewall] enforce (5.3)
	case <-l.nudges(): // the page's flood settings (SEC-FLOOD)
	case c := <-l.vpnCalls():
		l.vpn(ctx, c)
	case c := <-l.ovpnCalls():
		l.ovpn(ctx, c)
	case c := <-l.fwdCalls():
		l.forward(ctx, c)
	case c := <-calls:
		a := l.Mode.handle(ctx, c, l.Clock.Mono())
		l.modeStatus()
		c.reply <- a
	case o := <-l.Mode.autoResults():
		l.Mode.autoStep(ctx, o, l.Clock.Mono())
	case h := <-l.fo.results:
		l.failoverResult(ctx, h, l.Kernel.Current())
	case <-confirm.C():
		changed := false
		if calls != nil {
			changed = l.Mode.tick(ctx, l.Clock.Mono())
		}
		l.failoverTick(ctx, l.Kernel.Current())
		return changed, true
	}
	return true, true
}

// ConfirmCheck is how often a pending mode change's deadline is checked.
const ConfirmCheck = time.Second

func (l *Loop) modeStatus() {
	if l.Mode == nil || l.Firewall == nil {
		return
	}
	ms := l.Mode.sw.Status(l.Clock.Mono())
	ds, ws, cv := l.Mode.ap.dhcpStatus(), l.Mode.ap.wanStatus(), l.Mode.choiceView()
	l.mu.Lock()
	l.st.Mode, l.st.DHCP, l.st.WAN, l.st.Choice, l.st.Share = &ms, ds, ws, cv, l.Mode.shareView()
	l.mu.Unlock()
}

// Backstop is the period of a step without an event (brief N-02 5.3: verify every 60 s).
const Backstop = time.Minute

func (l *Loop) step(ctx context.Context, s *rtnl.Snapshot) {
	for idx, ln := range s.Links {
		if l.known[idx] != ln.Name && ln.Name != "" {
			if a := link.LinkTune(l.Tuner, ln.Name); len(a.Failed) > 0 {
				l.log("netd_link_tune_failed")
			}
		}
	}
	l.known = map[int32]string{}
	for idx, ln := range s.Links {
		l.known[idx] = ln.Name
	}
	now := l.Clock.Mono()
	dead := l.reaper.Scan(s, now)
	removed := l.reaper.Reap(ctx, l.Kernel, dead, now, func(link.Dead, error) { l.log("netd_route_remove_failed") })
	for range removed {
		l.log("netd_default_route_removed")
	}
	m := link.MeasuringLink(link.Input{Snap: s, Pick: link.PickAuto, Mode: link.ModeStandalone})
	res := l.resolver(s, m)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Mode != nil && l.Mode.auto != nil {
		l.Mode.auto.wanSeen = m.Link // the WAN port when nothing names it
	}
	l.st.Measuring = Measuring{State: m.State, Link: m.Link, Class: m.Class, Reason: m.Reason,
		RouteLink: m.RouteLink, HasV4: m.SourceV4.IsValid(), HasV6: m.SourceV6.IsValid()}
	l.st.Dead = deadRows(s, dead, removed)
	l.st.Removed += uint64(len(removed))
	l.st.Resolver = res
	l.st.Events = s.Events
	l.st.Uplinks = l.uplinks(s)
	if l.Mode != nil {
		l.st.USB = l.Mode.usbView(s) // every link event: a USB device plugged in or out
	}
	if l.Firewall != nil {
		l.mu.Unlock()
		l.Firewall.Step(ctx, s)
		fw := l.Firewall.Status()
		l.noteFlood(fw.Flood)
		if l.Mode != nil && l.Mode.ap != nil {
			l.Mode.ap.refreshVPN(s)
		}
		l.mu.Lock()
		l.st.Firewall = &fw
	}
}

// uplinks is the uplink view of the snapshot (nil without a settings reader).
func (l *Loop) uplinks(s *rtnl.Snapshot) *UplinkView {
	if l.Uplinks == nil {
		return nil
	}
	c, err := l.Uplinks()
	l.fo.cfg, l.fo.cfgErr, l.fo.hasCfg = c, err, true
	if err != nil {
		return &UplinkView{State: "config_invalid", Links: []uplink.Uplink{}}
	}
	v := &UplinkView{State: "ok", Mode: c.Mode, Links: uplink.List(s, c)}
	if l.Echo != nil {
		fv := l.fo.view
		if fv.State == "" {
			fv = FailoverView{State: uplink.FailoverOff, Primary: uplink.HealthUnknown, Backup: uplink.HealthUnknown}
		}
		v.Failover = &fv
		for i := range v.Links {
			switch v.Links[i].Role {
			case uplink.RolePrimary:
				v.Links[i].Health = fv.Primary
			case uplink.RoleBackup:
				v.Links[i].Health = fv.Backup
			}
		}
	}
	return v
}

// resolver composes from what netd has learned. Before N-05 and N-12 nothing is learned, so the
// composer writes nothing ("no_input") and the base's resolver stays as it is.
func (l *Loop) resolver(s *rtnl.Snapshot, m link.Result) string {
	in := link.ResolverIn{RouteLink: m.Index, HasV6Def: hasDefault(s, 6)}
	if len(link.Compose(in).Servers) == 0 {
		return "no_input"
	}
	if l.Resolver == nil {
		return "report_only"
	}
	if _, err := l.composer.Apply(in); err != nil {
		return "write_failed"
	}
	return "ok"
}

func hasDefault(s *rtnl.Snapshot, fam int) bool {
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && r.Dst.Addr().Is4() == (fam == 4) {
			return true
		}
	}
	return false
}

func deadRows(s *rtnl.Snapshot, dead []link.Dead, removed []link.Removed) []DeadRow {
	out := []DeadRow{}
	for _, d := range dead {
		idx := d.Route.Link
		if len(d.Hops) > 0 {
			idx = d.Hops[0].Link
		}
		fam := 6
		if d.Route.Dst.Addr().Is4() {
			fam = 4
		}
		out = append(out, DeadRow{Link: s.Links[idx].Name, Family: fam, Metric: d.Route.Metric,
			Foreign: d.Foreign, Removed: wasRemoved(removed, idx, d.Route.Metric)})
	}
	return out
}

func wasRemoved(rs []link.Removed, idx int32, metric uint32) bool {
	for _, r := range rs {
		if r.Link == idx && r.Metric == metric {
			return true
		}
	}
	return false
}
