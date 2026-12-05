//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"strconv"
	"strings"

	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// Wired priority and the cable per port (package NETGAPS item 2; Python's
// enforce_wired_default_route_priority, /api/network/lan-topology). net.ports lists the wired
// ports with their carrier and link speed. net.wired gives each wired port that has a cable, a
// usable IPv4 address and a foreign IPv4 default route of a higher metric an own default route
// via the same gateway with the wired role's metric (50), so the cable wins over Wi-Fi for every
// unbound socket; the foreign route stays. The route is NMB's (protocol 229): the reaper removes
// it once the cable or its address is gone (NF-N01-1), so it never outlives the cable as
// Python's did (2026-11-08). Router mode's routes are the mode's: refused there.

// The verbs.
const (
	OpNetPorts = "net.ports"
	OpNetWired = "net.wired"
)

// CodeRouterMode means net.wired is not for router mode.
const CodeRouterMode = "router_mode"

// PortView is one wired port; Speed is absent when the kernel does not know it (no cable, a
// virtual port).
type PortView struct {
	Name     string `json:"name"`
	Carrier  bool   `json:"carrier"`
	Speed    *int   `json:"speed_mbps,omitempty"`
	Priority bool   `json:"wired_priority"` // NMB's wired default route is on the port
}

// sysNet is the sysfs folder of the links.
const sysNet = "/sys/class/net/"

// linkSpeed reads a link's speed in Mbit/s (sysfs "speed"; -1 or an error: unknown).
func linkSpeed(read func(string) []byte, name string) (int, bool) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(read(sysNet + name + "/speed"))))
	return v, err == nil && v > 0
}

func wiredMetric() uint32 { m, _ := link.Metric(link.RoleWired); return m }

// portNames are the links of s that names keeps (wiredPorts; a test's veth ends).
type portNames func(s *rtnl.Snapshot) []string

// ports is the view of the wired ports of s.
func ports(s *rtnl.Snapshot, names portNames, read func(string) []byte) []PortView {
	out := []PortView{}
	for _, name := range names(s) {
		idx := linkIndex(s, name)
		p := PortView{Name: name, Carrier: s.Links[idx].Carrier, Priority: hasWiredRoute(s, idx)}
		if v, ok := linkSpeed(read, name); ok && p.Carrier {
			p.Speed = &v
		}
		out = append(out, p)
	}
	return out
}

func hasWiredRoute(s *rtnl.Snapshot, idx int32) bool {
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && r.Owned() && r.Link == idx && r.Metric == wiredMetric() && r.Dst.Addr().Is4() {
			return true
		}
	}
	return false
}

// wiredRoutes are the own default routes net.wired adds (see the top of the file).
func wiredRoutes(s *rtnl.Snapshot, names portNames) []rtnl.Route {
	var out []rtnl.Route
	for _, name := range names(s) {
		idx := linkIndex(s, name)
		if _, ok := s.UsableAddr(idx, 4); !ok || !s.Links[idx].Carrier || hasWiredRoute(s, idx) {
			continue
		}
		if gw, ok := foreignGateway(s, idx); ok {
			out = append(out, rtnl.Route{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
				Gateway: gw, Link: idx, Metric: wiredMetric(), Protocol: rtnl.ProtoNMB})
		}
	}
	return out
}

// foreignGateway is the gateway of the link's foreign IPv4 default route whose metric is above
// the wired one.
func foreignGateway(s *rtnl.Snapshot, idx int32) (netip.Addr, bool) {
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && !r.Owned() && r.Link == idx && r.Gateway.Is4() && r.Metric > wiredMetric() {
			return r.Gateway, true
		}
	}
	return netip.Addr{}, false
}

// portsView answers net.ports.
func (m *ModeCtl) portsView() NetReply {
	s := m.snapshot()
	if s == nil {
		return NetReply{Code: CodeUnsupported}
	}
	return NetReply{Ports: ports(s, m.portNames, m.sysRead)}
}

// wiredPriority answers net.wired with the ports it gave the own route.
func (m *ModeCtl) wiredPriority(ctx context.Context) NetReply {
	s := m.snapshot()
	switch {
	case s == nil:
		return NetReply{Code: CodeUnsupported}
	case m.sw.Active() == link.ModeRouter:
		return NetReply{Code: CodeRouterMode}
	}
	done := []string{}
	for _, r := range wiredRoutes(s, m.portNames) {
		if err := m.ap.k.RouteReplace(ctx, r); err != nil {
			m.net.logf("netd net: wired route on %s: %v", s.Links[r.Link].Name, err)
			return NetReply{Code: mode.CodeApplyFailed, Wired: done}
		}
		done = append(done, s.Links[r.Link].Name)
	}
	m.net.logf("netd net: wired priority on %d ports", len(done))
	return NetReply{Applied: true, Wired: done}
}

func (m *ModeCtl) snapshot() *rtnl.Snapshot {
	if m.ap.k == nil {
		return nil
	}
	return m.ap.k.Current()
}
