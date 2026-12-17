//go:build !router

// Package ipv6lan implements DHCPv6 Prefix Delegation (RFC 8415 IA_PD) packet
// encoding/decoding, LAN /64 prefix carving, and ICMPv6 Router Advertisements (RFC 4861/8106).
package ipv6lan

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

const (
	MsgSolicit   byte = 1
	MsgAdvertise byte = 2
	MsgRequest   byte = 3
	MsgReply     byte = 7
	MsgRenew     byte = 5

	OptClientID = 1
	OptServerID = 2
	OptIAPD     = 25
	OptIAPrefix = 26
)

// PrefixLease is a delegated IPv6 prefix from an upstream DHCPv6-PD server.
type PrefixLease struct {
	Prefix    netip.Prefix
	Preferred uint32
	Valid     uint32
	ServerID  []byte
}

// EncodeSolicit builds a minimal DHCPv6 Solicit with ClientID and IA_PD.
func EncodeSolicit(xid [3]byte, clientDUID []byte, iaid uint32, hintLen uint8) []byte {
	buf := make([]byte, 0, 64)
	buf = append(buf, MsgSolicit, xid[0], xid[1], xid[2])
	buf = appendOpt(buf, OptClientID, clientDUID)
	ia := make([]byte, 12)
	binary.BigEndian.PutUint32(ia[0:4], iaid)
	if hintLen > 0 && hintLen <= 64 {
		hint := make([]byte, 25)
		hint[8] = hintLen
		ia = appendOpt(ia, OptIAPrefix, hint)
	}
	return appendOpt(buf, OptIAPD, ia)
}

func appendOpt(dst []byte, code uint16, val []byte) []byte {
	var hdr [4]byte
	binary.BigEndian.PutUint16(hdr[0:2], code)
	binary.BigEndian.PutUint16(hdr[2:4], uint16(len(val))) // #nosec G115 -- DHCPv6 option length bounded
	dst = append(dst, hdr[:]...)
	return append(dst, val...)
}

// ParseReply parses a DHCPv6 Advertise/Reply packet and extracts the first IA_PD prefix.
func ParseReply(pkt []byte, wantXID [3]byte) (PrefixLease, error) {
	if len(pkt) < 4 || (pkt[0] != MsgAdvertise && pkt[0] != MsgReply) {
		return PrefixLease{}, errors.New("dhcpv6: not an advertise/reply")
	}
	if pkt[1] != wantXID[0] || pkt[2] != wantXID[1] || pkt[3] != wantXID[2] {
		return PrefixLease{}, errors.New("dhcpv6: xid mismatch")
	}
	var out PrefixLease
	off := 4
	for off+4 <= len(pkt) {
		code := binary.BigEndian.Uint16(pkt[off : off+2])
		olen := int(binary.BigEndian.Uint16(pkt[off+2 : off+4]))
		off += 4
		if off+olen > len(pkt) {
			return PrefixLease{}, errors.New("dhcpv6: truncated option")
		}
		val := pkt[off : off+olen]
		off += olen
		switch code {
		case OptServerID:
			out.ServerID = append([]byte(nil), val...)
		case OptIAPD:
			if p, ok := parseIAPD(val); ok {
				out.Prefix, out.Preferred, out.Valid = p.Prefix, p.Preferred, p.Valid
			}
		}
	}
	if !out.Prefix.IsValid() {
		return PrefixLease{}, errors.New("dhcpv6: no ia_pd prefix")
	}
	return out, nil
}

func parseIAPD(val []byte) (PrefixLease, bool) {
	if len(val) < 12 {
		return PrefixLease{}, false
	}
	off := 12
	for off+4 <= len(val) {
		code := binary.BigEndian.Uint16(val[off : off+2])
		olen := int(binary.BigEndian.Uint16(val[off+2 : off+4]))
		off += 4
		if off+olen > len(val) {
			return PrefixLease{}, false
		}
		if code == OptIAPrefix && olen >= 25 {
			pref := binary.BigEndian.Uint32(val[off : off+4])
			valid := binary.BigEndian.Uint32(val[off+4 : off+8])
			plen := int(val[off+8])
			var ip16 [16]byte
			copy(ip16[:], val[off+9:off+25])
			addr := netip.AddrFrom16(ip16)
			if plen >= 32 && plen <= 64 {
				return PrefixLease{
					Prefix:    netip.PrefixFrom(addr, plen).Masked(),
					Preferred: pref,
					Valid:     valid,
				}, true
			}
		}
		off += olen
	}
	return PrefixLease{}, false
}

// DelegateLANPrefix carves a /64 LAN subnet and ::1 router address from a delegated prefix.
func DelegateLANPrefix(pd netip.Prefix, subnetIndex uint16) (netip.Prefix, netip.Addr, error) {
	if !pd.IsValid() || !pd.Addr().Is6() || pd.Bits() > 64 {
		return netip.Prefix{}, netip.Addr{}, errors.New("ipv6lan: delegated prefix must be <= /64")
	}
	base := pd.Masked().Addr().As16()
	if pd.Bits() < 64 {
		v := binary.BigEndian.Uint16(base[6:8])
		v |= subnetIndex
		binary.BigEndian.PutUint16(base[6:8], v)
	}
	lan := netip.PrefixFrom(netip.AddrFrom16(base), 64).Masked()
	gw := base
	gw[15] = 1
	return lan, netip.AddrFrom16(gw), nil
}
