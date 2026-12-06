//go:build !router

package fulld

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/speed/runner"
	"nmb/netd/link"
	"nmb/platform/linux/rtnl"
)

// The setup columns of a speed-test row (package SETUPCOL; Python nmb/common/net_setup.py):
// box_mode from nmb-netd's running mode (no nmb-netd socket: the box is a client on an existing
// network, standalone), uplink_kind from the kernel facts of the row's link (the default route's
// when the run was not bound), isp_path from that link's own IPv4 address.

// Python's bridge names (nmb/common/net_setup.py PASSTHROUGH_BRIDGE, ROUTER_LAN_BRIDGE).
const (
	passBridge = "br-pass"
	lanBridge  = "br-lan"
	arphrdPPP  = 512
	setupWait  = 2 * time.Second
)

// Box mode codes of the rows.
const (
	codeStandalone = "standalone"
	codeModeA      = "mode_a"
	codeModeB      = "mode_b"
)

var cgnatNet = netip.MustParsePrefix("100.64.0.0/10")

// setupReader reads the setup of a row.
type setupReader struct {
	mode     func() string
	snap     func() (*rtnl.Snapshot, error)
	classify func(rtnl.Link) string
}

func newSetupReader(dial netdsvc.Dial) setupReader {
	clk := clock.New(nil, nil)
	return setupReader{mode: func() string { return netdMode(dial, clk) }, snap: readSnapshot,
		classify: Places{}.newUplinkConf().classify}
}

// netdMode is nmb-netd's running mode as a row code; "" when not known.
func netdMode(dial netdsvc.Dial, clk clock.Clock) string {
	ctx, cancel := context.WithTimeout(context.Background(), setupWait)
	defer cancel()
	st, err := netdsvc.Read(ctx, dial, clk)
	if errors.Is(err, fs.ErrNotExist) {
		return codeStandalone
	}
	if err != nil || st.Mode == nil {
		return ""
	}
	return modeCode(st.Mode.Active)
}

// modeCode maps netd's mode word to the row code (mode_a router, mode_b bridge).
func modeCode(m string) string {
	switch m {
	case link.ModeStandalone:
		return codeStandalone
	case link.ModeRouter:
		return codeModeA
	case link.ModeBridge:
		return codeModeB
	}
	return ""
}

// read is the setup now; link "" is the default route's link.
func (s setupReader) read(name string) runner.Setup {
	out := runner.Setup{BoxMode: s.mode()}
	snap, err := s.snap()
	if err != nil || snap == nil {
		return out
	}
	l, ok := setupLink(snap, name)
	if !ok {
		return out
	}
	out.UplinkKind = s.kindOf(l, out.BoxMode)
	if out.UplinkKind != "" {
		out.ISPPath = ispPath(out.UplinkKind, ipv4Of(snap, l.Index))
	}
	return out
}

// setupLink is the named link, or the link of the IPv4 default route with the lowest metric.
func setupLink(s *rtnl.Snapshot, name string) (rtnl.Link, bool) {
	if name == "" {
		best, found := uint32(0), false
		var idx int32
		for _, r := range s.Routes {
			if r.Default() && r.Dst.Addr().Is4() && r.Link != 0 && (!found || r.Metric < best) {
				best, idx, found = r.Metric, r.Link, true
			}
		}
		if !found {
			return rtnl.Link{}, false
		}
		for _, l := range s.Links {
			if l.Index == idx {
				return l, true
			}
		}
		return rtnl.Link{}, false
	}
	for _, l := range s.Links {
		if l.Name == name {
			return l, true
		}
	}
	return rtnl.Link{}, false
}

// kindOf is Python's uplink_kind_live on kernel facts.
func (s setupReader) kindOf(l rtnl.Link, mode string) string {
	switch {
	case l.Kind == "ppp" || l.ARPType == arphrdPPP:
		return "pppoe"
	case l.Kind == "bond":
		return "lag"
	case l.Kind == "bridge":
		if l.Name == passBridge {
			return "passthrough"
		}
		if mode == codeModeB && l.Name != lanBridge {
			return "bridge"
		}
		return ""
	}
	switch s.classify(l) {
	case link.ClassWireless:
		return "wifi"
	case link.ClassUSB, link.ClassTether:
		return "usb"
	case link.ClassWired:
		return "ethernet"
	}
	return ""
}

// ipv4Of is the link's first usable IPv4 address.
func ipv4Of(s *rtnl.Snapshot, idx int32) netip.Addr {
	a, _ := s.UsableAddr(idx, 4)
	return a
}

// ispPath is Python's isp_path_for.
func ispPath(kind string, a netip.Addr) string {
	switch {
	case !a.IsValid():
		return ""
	case kind == "pppoe":
		return "direct_pppoe"
	case cgnatNet.Contains(a):
		return "direct_cgnat"
	case a.IsPrivate():
		return "behind_router"
	case a.IsGlobalUnicast():
		return "direct_public"
	}
	return ""
}
