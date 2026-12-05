//go:build !router

package fulld

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/web/api/netmode"
	"nmb/internal/web/server"
)

// netmodeView is netmode.get (owner only): nmb-netd's mode, the firewall's state, the
// measuring link with the dead default routes, and the LAN DHCP server with its leases (address
// and host name; the MAC masked by nmb-netd to its last two bytes).
type netmodeView struct {
	Mode      any `json:"mode"`
	Firewall  any `json:"firewall"`
	Measuring any `json:"measuring"`
	Dead      any `json:"dead_routes"`
	DHCP      any `json:"dhcp_server"`
	Uplinks   any `json:"uplinks"`
	Choice    any `json:"mode_choice"`            // network.mode, in auto with its reason (MODE-AUTO)
	USB       any `json:"usb_uplink"`             // package USBUP
	Share     any `json:"wifi_share"`             // package USBUP part 2
	Topo      any `json:"lan_topology,omitempty"` // package GAPS-6 item 7
}

// netmodeArea registers netmode.* over nmb-netd's socket (package N-03 part 3).
func netmodeArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := netmode.New(netmode.Deps{
			Status: func(ctx context.Context) (any, error) {
				st, err := netdsvc.Read(ctx, dial, clk)
				if err != nil {
					return nil, err
				}
				return netmodeView{Mode: st.Mode, Firewall: st.Firewall, Measuring: st.Measuring, Dead: st.Dead, DHCP: st.DHCP, Uplinks: st.Uplinks, Choice: st.Choice, USB: st.USB, Share: st.Share, Topo: st.Topo}, nil
			},
			Call: func(ctx context.Context, q netmode.Request) (netmode.Reply, error) {
				r := netdsvc.ModeRequest{Op: netdsvc.OpModeSet, Mode: q.Mode, LAN: q.LAN, WAN: q.WAN, DMZ: q.DMZ, ChangeID: q.ChangeID}
				if q.Confirm {
					r = netdsvc.ModeRequest{Op: netdsvc.OpModeConfirm, ChangeID: q.ChangeID}
				}
				a, err := netdsvc.CallMode(ctx, dial, clk, r)
				return netmode.Reply{Applied: a.Applied, Code: a.Code, ConfirmBy: a.ConfirmBy}, err
			},
			Net: func(ctx context.Context, q netmode.NetRequest) (netmode.NetReply, error) {
				a, err := netdsvc.CallNet(ctx, dial, clk, netdsvc.NetRequest{Op: "net." + q.Op, ChangeID: q.ChangeID, Values: q.Values})
				return netReply(a), err
			},
			Part: func(ctx context.Context, name string) (any, error) {
				st, err := netdsvc.Read(ctx, dial, clk)
				if err != nil {
					return nil, err
				}
				return statusPart(st, name), nil
			},
			ID:    newChangeID,
			Audit: p.Audit,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// netReply is nmb-netd's settings answer for the area; an absent part stays absent.
func netReply(a netdsvc.NetReply) netmode.NetReply {
	r := netmode.NetReply{Applied: a.Applied, Code: a.Code, Key: a.Key, ConfirmBy: a.ConfirmBy, Values: a.Values,
		Locked: a.Locked, Pending: a.Pending, Wired: a.Wired}
	if a.DNS != nil {
		r.DNS = a.DNS
	}
	if a.Ports != nil {
		r.Ports = a.Ports
	}
	if a.MAC != nil {
		r.MAC = a.MAC
	}
	return r
}

// statusPart is one part of nmb-netd's status (nil: unknown or absent).
func statusPart(st netdsvc.Status, name string) any {
	switch {
	case name == netmode.PartUSB && st.USB != nil:
		return st.USB
	case name == netmode.PartShare && st.Share != nil:
		return st.Share
	}
	return nil
}
