//go:build !router

package capture

import (
	"encoding/binary"
	"net/netip"
)

// Ether types and IP protocol numbers the capture reads.
const (
	etherIPv4 = 0x0800
	etherIPv6 = 0x86DD
	etherARP  = 0x0806
	ipTCP     = 6
	ipUDP     = 17
	ipICMP    = 1
	ipICMPv6  = 58
)

// Classes of the live count (the page translates them).
const (
	ClassTCP   = "tcp"
	ClassUDP   = "udp"
	ClassICMP  = "icmp"
	ClassARP   = "arp"
	ClassOther = "other"
)

// Packet is what the capture reads of a network-layer packet: its class, its addresses and, for
// TCP and UDP, its ports. A header that is cut short leaves the packet "other".
type Packet struct {
	Class    string
	Src, Dst netip.Addr
	SPort    uint16
	DPort    uint16
	hasPorts bool
}

// Parse reads a packet (the bytes after the link layer, as an AF_PACKET datagram socket gives
// them) of the given ether type. Network byte order throughout.
func Parse(ether uint16, b []byte) Packet {
	var p Packet
	var proto byte
	var rest []byte
	switch {
	case ether == etherARP:
		return Packet{Class: ClassARP}
	case ether == etherIPv4 && len(b) >= 20 && b[0]>>4 == 4:
		ihl := int(b[0]&0x0f) * 4
		if ihl < 20 || len(b) < ihl {
			return Packet{Class: ClassOther}
		}
		p.Src, p.Dst = netip.AddrFrom4([4]byte(b[12:16])), netip.AddrFrom4([4]byte(b[16:20]))
		proto, rest = b[9], b[ihl:]
		if binary.BigEndian.Uint16(b[6:8])&0x1fff != 0 { // a later fragment has no ports
			rest = nil
		}
	case ether == etherIPv6 && len(b) >= 40 && b[0]>>4 == 6:
		p.Src, p.Dst = netip.AddrFrom16([16]byte(b[8:24])), netip.AddrFrom16([16]byte(b[24:40]))
		proto, rest = b[6], b[40:]
	default:
		return Packet{Class: ClassOther}
	}
	switch proto {
	case ipTCP, ipUDP:
		p.Class = ClassTCP
		if proto == ipUDP {
			p.Class = ClassUDP
		}
		if len(rest) >= 4 {
			p.SPort, p.DPort, p.hasPorts = binary.BigEndian.Uint16(rest[0:2]), binary.BigEndian.Uint16(rest[2:4]), true
		}
	case ipICMP, ipICMPv6:
		p.Class = ClassICMP
	default:
		p.Class = ClassOther
	}
	return p
}

// Match reports whether the packet passes every member of the filter that is set.
func (f Filter) Match(p Packet) bool {
	if f.Empty() {
		return true
	}
	if f.Host.IsValid() && p.Src != f.Host && p.Dst != f.Host {
		return false
	}
	if f.Proto != "" && p.Class != f.Proto {
		return false
	}
	if f.Port != 0 {
		if !p.hasPorts || p.SPort != f.Port && p.DPort != f.Port {
			return false
		}
	}
	return true
}
