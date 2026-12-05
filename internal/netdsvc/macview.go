//go:build !router

package netdsvc

import (
	"net"

	"nmb/internal/netd/firewall"
	"nmb/netd/uplink"
)

// The WAN port's hardware addresses for the page (package NETGAPS item 1; Python's GET
// /api/network/mac): the link netd uses as WAN, its address now, its factory address and
// network.wan_mac. Setting a locally administered or cloned address, or the factory one back, is
// net.set of wan_mac with its timed confirm (wan.Load refuses a group or all-zero address); netd
// gives the address to the WAN link in router mode (wanmac.go).

// OpNetMAC is the read-only verb.
const OpNetMAC = "net.mac"

// CodeNoWAN means no link is known as the WAN (no router mode yet, no network.wan_interface).
const CodeNoWAN = "no_wan_link"

// MACView is the WAN link's addresses; an address the kernel did not give is absent.
type MACView struct {
	Link    string `json:"link"`
	Current string `json:"current,omitempty"`
	// Factory is IFLA_PERM_ADDRESS, else the address netd kept before it changed the link's.
	Factory string `json:"factory,omitempty"`
	Setting string `json:"setting,omitempty"` // network.wan_mac ("": the link's own)
}

// wanLinkName is the WAN of router mode (running, planned or last), else the one whose address
// netd changed, else network.wan_interface.
func (m *ModeCtl) wanLinkName() string {
	if w := m.ap.wan; w != nil && w.st.Link != "" {
		return w.st.Link
	}
	for _, r := range [...]string{routerWAN(m.ap.cur), routerWAN(m.ap.last)} {
		if r != "" {
			return r
		}
	}
	if m.ap.wanMAC != nil {
		return m.ap.wanMAC.Link
	}
	raw, _, err := netValues(m.net.root, m.net.store, uplink.Keys)
	if err != nil {
		return ""
	}
	c, err := uplink.Load(raw)
	if err != nil {
		return ""
	}
	return c.Primary
}

func (m *ModeCtl) macView() NetReply {
	name := m.wanLinkName()
	if name == "" {
		return NetReply{Code: CodeNoWAN}
	}
	v := MACView{Link: name}
	if m.ap.k != nil {
		if s := m.ap.k.Current(); s != nil {
			if idx := linkIndex(s, name); idx > 0 {
				v.Current, v.Factory = macText(s.Links[idx].MAC), macText(s.Links[idx].PermMAC)
			}
		}
	}
	if r := m.ap.wanMAC; v.Factory == "" && r != nil && r.Link == name {
		v.Factory = r.Own
	}
	if raw, _, err := netValues(m.net.root, m.net.store, []string{"wan_mac"}); err == nil {
		v.Setting = raw["wan_mac"]
	}
	return NetReply{MAC: &v}
}

func routerWAN(r *firewall.RouterLinks) string {
	if r == nil {
		return ""
	}
	return r.WAN
}

// macText is an Ethernet address as text; anything else (absent, all zeros) is "".
func macText(hw net.HardwareAddr) string {
	if len(hw) != 6 || [6]byte(hw) == ([6]byte{}) {
		return ""
	}
	return hw.String()
}
