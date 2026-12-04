//go:build !router

package netdsvc

import (
	"context"
	"net"

	wanplan "nmb/internal/netd/wan"
	"nmb/platform/linux/rtnl"
)

// The WAN link's hardware address (network.wan_mac): set before the DHCP or PPPoE client starts
// and put back when router mode ends. The link's own address is kept in mode.json, so a restart
// in between still puts it back.

// MACWriter sets a link's hardware address (rtnl.Backend.LinkSetMAC).
type MACWriter interface {
	LinkSetMAC(ctx context.Context, index int32, mac [6]byte) error
}

// macRecord is the WAN link whose address NMB changed, with the link's own address.
type macRecord struct {
	Link string `json:"link"`
	Own  string `json:"own"` // aa:bb:cc:dd:ee:ff
}

func (a *applier) macWriter() MACWriter {
	m, _ := a.wanW.(MACWriter)
	return m
}

// setMAC writes mac on the link, down and up around it; it returns false when nothing could be
// written (no writer, no link).
func (a *applier) setMAC(ctx context.Context, idx int32, mac [6]byte) bool {
	w := a.macWriter()
	if w == nil || idx <= 0 {
		return false
	}
	_ = a.wanW.LinkSetUp(ctx, idx, false)
	err := w.LinkSetMAC(ctx, idx, mac)
	_ = a.wanW.LinkSetUp(ctx, idx, true)
	return err == nil
}

// applyMAC gives the WAN link the plan's address (or its own one back) and returns the address
// the link has now.
func (a *applier) applyMAC(ctx context.Context, s *rtnl.Snapshot, link string, want wanplan.MAC) [6]byte {
	idx := linkIndex(s, link)
	var cur [6]byte
	if idx > 0 && len(s.Links[idx].MAC) == 6 {
		cur = [6]byte(s.Links[idx].MAC)
	}
	if a.wanMAC != nil && a.wanMAC.Link != link {
		a.restoreMAC(ctx) // another WAN link than before: its own address back first
	}
	switch {
	case want == (wanplan.MAC{}):
		if a.wanMAC != nil {
			if own, ok := a.restoreMAC(ctx); ok {
				return own
			}
		}
		return cur
	case [6]byte(want) == cur:
		return cur
	}
	if a.wanMAC == nil {
		a.wanMAC = &macRecord{Link: link, Own: net.HardwareAddr(cur[:]).String()}
	}
	if !a.setMAC(ctx, idx, want) {
		return cur
	}
	return want
}

// restoreMAC puts the link's own address back (leaving router mode).
func (a *applier) restoreMAC(ctx context.Context) ([6]byte, bool) {
	r := a.wanMAC
	if r == nil {
		return [6]byte{}, false
	}
	hw, err := net.ParseMAC(r.Own)
	if err != nil || len(hw) != 6 {
		a.wanMAC = nil
		return [6]byte{}, false
	}
	own := [6]byte(hw)
	idx := int32(0)
	if s := a.k.Current(); s != nil {
		idx = linkIndex(s, r.Link)
	}
	if idx <= 0 {
		return own, false // the link is gone: kept, for when it comes back
	}
	if a.setMAC(ctx, idx, own) {
		a.wanMAC = nil
		a.wanLogf("netd_wan_mac_restored")
		return own, true
	}
	return own, false
}
