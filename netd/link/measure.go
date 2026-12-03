package link

import (
	"net/netip"
	"sort"

	"nmb/platform/linux/rtnl"
)

// Choice states (brief N-01 3.3, N01-R02).
const (
	StateOK        = "ok"
	StateNoAddress = "no_address"
	StateNotFound  = "not_found"
	StateNone      = "none"
)

// Settings of [network] measurement_link.
const (
	PickAuto     = "auto"
	PickEthernet = "ethernet"
	PickWiFi     = "wifi"
	PickUSB      = "usb"
)

// Modes as N-03 resolves them.
const (
	ModeStandalone = "standalone"
	ModeRouter     = "router"
	ModeBridge     = "bridge"
)

// Input is everything MeasuringLink decides from (brief N-01 3.3).
type Input struct {
	Snap      *rtnl.Snapshot
	Class     Classifier // nil: Classify
	Pin       string     // per-test pin (job interface) or a link name in measurement_interface
	Pick      string     // measurement_link
	Mode      string
	RouterWAN string // N-03's WAN link in router mode
	Bridge    string // N-03's bridge in bridge mode
	WiFi      string // N-08's uplink link
	USB       string // N-10's link
	USBRole   string
	SharedLAN string // N-08's shared LAN port, never a candidate
	WAN, WAN2 string // [network] wan_interface, wan2_interface
	UseWAN2   bool   // measurement_interface wan2/secondary
}

// Result is the choice. Link is empty for not_found and none.
type Result struct {
	State     string
	Link      string
	Index     int32
	SourceV4  netip.Addr
	SourceV6  netip.Addr
	Class     string
	Role      string
	Reason    string
	RouteLink string // main-table default-route link (IPv4, else IPv6)
}

// MeasuringLink is the one choice for the probe, the tests and the setup (brief N-01 3.3).
func MeasuringLink(in Input) Result {
	if in.Class == nil {
		in.Class = Classify
	}
	r := measuring(in)
	r.RouteLink = name(in.Snap, defaultLink(in.Snap, 4))
	if r.RouteLink == "" {
		r.RouteLink = name(in.Snap, defaultLink(in.Snap, 6))
	}
	return r
}

func measuring(in Input) Result {
	switch {
	case in.Pin != "":
		return named(in, in.Pin, false, "pinned")
	case in.Pick == PickWiFi:
		return named(in, in.WiFi, false, "wifi")
	case in.Pick == PickUSB:
		r := named(in, in.USB, true, "usb")
		r.Role = in.USBRole
		return r
	case in.Pick == PickEthernet:
		if r, ok := wired(in); ok {
			return r
		}
		return named(in, in.WAN, false, "no_wired_link")
	}
	return auto(in)
}

func auto(in Input) Result {
	switch in.Mode {
	case ModeRouter:
		r := named(in, in.RouterWAN, false, "router_wan")
		if r.State != StateOK {
			r.Reason = "router_wan_down"
		}
		return r
	case ModeBridge:
		return named(in, in.Bridge, true, "bridge")
	}
	if r, ok := wired(in); ok {
		return r
	}
	if in.UseWAN2 && in.WAN2 != "" {
		return named(in, in.WAN2, false, "wan2")
	}
	if in.WAN != "" {
		if r := named(in, wanOrMaster(in), false, "wan"); r.State != StateNotFound {
			return r
		}
	}
	for _, fam := range []int{4, 6} {
		if r, ok := viaDefault(in, fam); ok {
			return r
		}
	}
	return Result{State: StateNone, Reason: "no_link"}
}

// viaDefault is the default-route link of the family, never a VPN link (N01-R03).
func viaDefault(in Input, fam int) (Result, bool) {
	l, ok := in.Snap.Links[defaultLink(in.Snap, fam)]
	if !ok || remote(in.Class(l)) {
		return Result{}, false
	}
	r := result(in, l, false, "default_route")
	if l.Name == in.USB {
		r.Role = in.USBRole
	}
	return r, true
}

// wanOrMaster is the configured WAN's bridge master when it is a bridge port, else the WAN.
func wanOrMaster(in Input) string {
	l, ok := byName(in.Snap, in.WAN)
	if ok && l.Master != 0 {
		if m, ok := in.Snap.Links[l.Master]; ok && m.Kind == "bridge" {
			return m.Name
		}
	}
	return in.WAN
}

// wired is the wired priority of standalone: the configured WAN first, then ascending ifindex.
func wired(in Input) (Result, bool) {
	var cands []rtnl.Link
	for _, l := range in.Snap.Links {
		c := in.Class(l)
		if (c == ClassWired || c == ClassUSB) && l.Carrier && l.AdminUp() && l.SlaveKind == "" &&
			l.Name != in.SharedLAN && usable(in.Snap, l.Index) {
			cands = append(cands, l)
		}
	}
	if len(cands) == 0 {
		return Result{}, false
	}
	sort.Slice(cands, func(i, j int) bool {
		wi, wj := cands[i].Name == in.WAN, cands[j].Name == in.WAN
		if wi != wj {
			return wi
		}
		return cands[i].Index < cands[j].Index
	})
	return result(in, cands[0], false, "wired"), true
}

func named(in Input, n string, v4only bool, reason string) Result {
	l, ok := byName(in.Snap, n)
	if !ok {
		return Result{State: StateNotFound, Reason: reason}
	}
	return result(in, l, v4only, reason)
}

func result(in Input, l rtnl.Link, v4only bool, reason string) Result {
	r := Result{State: StateNoAddress, Link: l.Name, Index: l.Index, Class: in.Class(l), Reason: reason}
	r.SourceV4, _ = in.Snap.UsableAddr(l.Index, 4)
	if !v4only {
		r.SourceV6, _ = in.Snap.UsableAddr(l.Index, 6)
	}
	if r.SourceV4.IsValid() || r.SourceV6.IsValid() {
		r.State = StateOK
	}
	return r
}

func usable(s *rtnl.Snapshot, idx int32) bool {
	_, ok4 := s.UsableAddr(idx, 4)
	_, ok6 := s.UsableAddr(idx, 6)
	return ok4 || ok6
}

func byName(s *rtnl.Snapshot, n string) (rtnl.Link, bool) {
	if n == "" || s == nil {
		return rtnl.Link{}, false
	}
	for _, l := range s.Links {
		if l.Name == n {
			return l, true
		}
	}
	return rtnl.Link{}, false
}

func name(s *rtnl.Snapshot, idx int32) string {
	if l, ok := s.Links[idx]; ok && idx != 0 {
		return l.Name
	}
	return ""
}

// defaultLink is the link of the main table's best default route of the family (lowest metric;
// a multipath route counts by its first hop).
func defaultLink(s *rtnl.Snapshot, fam int) int32 {
	if s == nil {
		return 0
	}
	var best int32
	var metric uint32
	for _, r := range s.Routes {
		if r.Table != rtnl.TableMain || !r.Default() || (fam == 4) != r.Dst.Addr().Is4() {
			continue
		}
		idx := r.Link
		if len(r.Hops) > 0 {
			idx = r.Hops[0].Link
		}
		if idx != 0 && (best == 0 || r.Metric < metric) {
			best, metric = idx, r.Metric
		}
	}
	return best
}
