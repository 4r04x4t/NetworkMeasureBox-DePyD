package dhcpd

import (
	"net/netip"
	"time"
)

// Plan is what the server hands out.
type Plan struct {
	Addr       netip.Prefix // the box's LAN address with the LAN's prefix
	Start, End netip.Addr
	Lease      time.Duration // 0: infinite
	DNS        []netip.Addr
}

var broadcast4 = netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), 68)

// Handler answers one request from the pool; it is the server without its socket.
type Handler struct {
	Plan Plan
	Pool *Pool
	Own  [6]byte // the LAN link's MAC: the box's own probe is never answered
}

// Handle gives the reply and where it goes; ok false: no answer (RFC 2131 4.3).
func (h *Handler) Handle(m Msg) ([]byte, netip.AddrPort, bool) {
	if m.Op != 1 || m.GIAddr.IsValid() || m.CHAddr == h.Own || m.CHAddr == [6]byte{} {
		return nil, netip.AddrPort{}, false // relays are not served
	}
	self := h.Plan.Addr.Addr()
	switch m.Type {
	case Discover:
		a, ok := h.Pool.Offer(m.CHAddr, m.ReqIP)
		return h.reply(Offer, m, a, ok)
	case Request:
		return h.request(m, self)
	case Release:
		if m.ServerID == self {
			h.Pool.Release(m.CHAddr, m.CIAddr)
		}
	case Decline:
		if m.ServerID == self {
			h.Pool.Decline(m.CHAddr, m.ReqIP)
		}
	case Inform:
		return h.reply(Inform, m, netip.Addr{}, m.CIAddr.IsValid() && h.Plan.Addr.Contains(m.CIAddr))
	}
	return nil, netip.AddrPort{}, false
}

// request: SELECTING names a server (another one: forget the offer); INIT-REBOOT asks for its
// old address; RENEWING and REBINDING fill ciaddr. Authoritative: a wrong address is a NAK.
func (h *Handler) request(m Msg, self netip.Addr) ([]byte, netip.AddrPort, bool) {
	a := m.ReqIP
	switch {
	case m.ServerID.IsValid() && m.ServerID != self:
		h.Pool.Release(m.CHAddr, a)
		return nil, netip.AddrPort{}, false
	case !a.IsValid():
		a = m.CIAddr
	}
	if !a.IsValid() {
		return nil, netip.AddrPort{}, false
	}
	if h.Pool.Commit(m.CHAddr, a, m.Hostname) {
		return h.reply(Ack, m, a, true)
	}
	return h.reply(Nak, m, netip.Addr{}, true)
}

func (h *Handler) reply(t byte, m Msg, a netip.Addr, ok bool) ([]byte, netip.AddrPort, bool) {
	if !ok {
		return nil, netip.AddrPort{}, false
	}
	r := Reply{Type: t, To: m, YIAddr: a, Server: h.Plan.Addr.Addr(), Mask: h.Plan.Addr, Lease: h.Plan.Lease,
		Router: h.Plan.Addr.Addr(), DNS: h.Plan.DNS}
	dst := broadcast4
	if t != Nak && m.CIAddr.IsValid() {
		dst = netip.AddrPortFrom(m.CIAddr, 68)
	}
	return Build(r), dst, true
}
