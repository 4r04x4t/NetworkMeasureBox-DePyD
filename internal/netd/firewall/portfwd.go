package firewall

import (
	"fmt"
	"net/netip"
	"slices"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nft"
)

// Port forwarding (package GAPS item 4): router mode's owner opens a port of the uplink to one
// LAN host. The rules sit in nmb_nat's prerouting chain (dnat, IPv4 only); the forward chain
// already passes "ct status dnat" from the uplinks, and nothing else of the model changes.

// MaxForwards bounds the list.
const MaxForwards = 32

// Forward protocols.
const (
	ProtoTCP = "tcp"
	ProtoUDP = "udp"
)

// PortForward is one rule: Port of the uplink to To:ToPort.
type PortForward struct {
	Proto  string     `json:"proto"`
	Port   uint16     `json:"port"`
	To     netip.Addr `json:"to"`
	ToPort uint16     `json:"to_port"`
}

// Reserved reports whether proto/port is one the box uses itself on an uplink: the ports the
// VPN may not take either (SSH and the web page, as the owner may come in over the WAN, DNS,
// the DHCP and DHCPv6 client ports, iperf3), 80, 443 and NTP, and the VPN's own port. A
// forward of one of them would take it from the box.
func Reserved(proto string, port uint16, vpnPort uint16) bool {
	switch {
	case port == 0, slices.Contains(reservedPorts, port), port == 80, port == 443:
		return true
	case proto == ProtoUDP && (port == 123 || port == vpnPort):
		return true
	}
	return false
}

// CheckForwards refuses a list that is too long, has a bad member, a reserved port or the same
// outside port twice, or a target outside lan or on the box's own address in it. It answers
// the index and a code ("" when the list is taken).
func CheckForwards(fs []PortForward, lan netip.Prefix, vpnPort uint16) (int, string) {
	if len(fs) > MaxForwards {
		return MaxForwards, "too_many"
	}
	seen := map[string]bool{}
	for i, f := range fs {
		key := fmt.Sprint(f.Proto, f.Port)
		switch {
		case f.Proto != ProtoTCP && f.Proto != ProtoUDP, f.Port == 0, f.ToPort == 0:
			return i, "invalid"
		case Reserved(f.Proto, f.Port, vpnPort):
			return i, "port_in_use"
		case seen[key]:
			return i, "duplicate"
		case !unicast4(f.To) || !lan.IsValid() || !lan.Contains(f.To) || (lan.Bits() > 0 && (f.To == lan.Addr() || f.To == lan.Masked().Addr() || isBroadcast(f.To, lan))):
			return i, "not_in_lan"
		}
		seen[key] = true
	}
	return -1, ""
}

func unicast4(a netip.Addr) bool {
	return a.Is4() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func isBroadcast(a netip.Addr, p netip.Prefix) bool {
	if p.Bits() >= 31 {
		return false
	}
	b := a.As4()
	n := p.Masked().Addr().As4()
	host := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	net := uint32(n[0])<<24 | uint32(n[1])<<16 | uint32(n[2])<<8 | uint32(n[3])
	return host|net == host && host == net|(1<<(32-p.Bits())-1)
}

// SetForwards sets the list (nil or empty: none); a list CheckForwards refuses (with any LAN)
// is refused whole. The LAN check is the caller's, with the plan's prefix.
func (c *Controller) SetForwards(fs []PortForward) bool {
	vpnPort := uint16(0)
	if c.vpn != nil {
		vpnPort = c.vpn.Port
	}
	if _, code := CheckForwards(fs, anyLAN, vpnPort); code != "" {
		return false
	}
	c.forwards = slices.Clone(fs)
	return true
}

// anyLAN is the LAN of SetForwards' own check: every unicast IPv4 address.
var anyLAN = netip.PrefixFrom(netip.IPv4Unspecified(), 0)

// ForwardOff is a kept forward left out of nmb_nat, with why.
type ForwardOff struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// Reasons a kept forward is left out.
const (
	OffVPNPort = "vpn_port"   // the VPN took the port after the list was set
	OffNoLAN   = "no_lan"     // no LAN prefix to check against
	OffLAN     = "not_in_lan" // the target is not (or no more) a host of the live LAN
)

// activeForwards is the list checked against the live state at every step: the LAN prefix as
// it is now (a changed LAN, a restart with a kept file, router mode entered again: a target
// outside it is never forwarded) and the VPN's port. What is left out is reported.
func (c *Controller) activeForwards() ([]PortForward, []ForwardOff) {
	lan := netip.Prefix{}
	if c.LAN != nil {
		lan = c.LAN()
	}
	vpnPort := uint16(0)
	if c.vpn != nil {
		vpnPort = c.vpn.Port
	}
	var on []PortForward
	var off []ForwardOff
	for i, f := range c.forwards {
		_, code := CheckForwards([]PortForward{f}, lan, 0)
		switch {
		case vpnPort != 0 && f.Proto == ProtoUDP && f.Port == vpnPort,
			f.Port == c.ovpnPort(f.Proto) && f.Port != 0:
			off = append(off, ForwardOff{i, OffVPNPort})
		case !lan.IsValid():
			off = append(off, ForwardOff{i, OffNoLAN})
		case code != "":
			off = append(off, ForwardOff{i, OffLAN})
		default:
			on = append(on, f)
		}
	}
	return on, off
}

// Forwards is the list in effect.
func (c *Controller) Forwards() []PortForward { return slices.Clone(c.forwards) }

// prerouting is nmb_nat's dnat chain for the list on every uplink (nil: no chain).
func prerouting(r RouterLinks, fs []PortForward) *nft.Chain {
	if len(fs) == 0 {
		return nil
	}
	var rules []nft.Rule
	for _, up := range r.uplinks() {
		for _, f := range fs {
			l4 := uint8(unix.IPPROTO_TCP)
			if f.Proto == ProtoUDP {
				l4 = unix.IPPROTO_UDP
			}
			rules = append(rules, nft.Rule{Match: []nft.Match{iif(up), {Kind: nft.NfProto, U8: unix.NFPROTO_IPV4},
				{Kind: nft.L4Proto, U8: l4}, {Kind: nft.DPort, U16: f.Port}}, Stmt: nft.DNAT, To: f.To.As4(), ToPort: f.ToPort})
		}
	}
	return &nft.Chain{Name: "prerouting", Type: nft.TypeNAT, Hook: nft.HookPrerouting, Priority: nft.PrioDstNAT, Rules: rules}
}
