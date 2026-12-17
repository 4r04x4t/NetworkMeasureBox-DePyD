//go:build !router

package ipv6lan

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
)

const (
	icmpv6RA        byte = 134
	raOptSrcMAC     byte = 1
	raOptPrefixInfo byte = 3
	raOptRDNSS      byte = 25
)

// RAConfig configures one ICMPv6 Router Advertisement payload.
type RAConfig struct {
	RouterLifetime uint16
	Prefix         netip.Prefix
	PreferredLife  uint32
	ValidLife      uint32
	DNS            []netip.Addr
	SrcMAC         net.HardwareAddr
}

// BuildRA encodes an ICMPv6 Type 134 Router Advertisement packet (checksum left 0 for kernel ICMPv6 socket).
func BuildRA(c RAConfig) ([]byte, error) {
	if !c.Prefix.IsValid() || !c.Prefix.Addr().Is6() || c.Prefix.Bits() != 64 {
		return nil, errors.New("ipv6lan: RA requires a /64 IPv6 prefix")
	}
	// 16-byte RA header: type(1), code(1), csum(2), cur_hop_limit(1), flags(1), lifetime(2), reachable(4), retrans(4)
	buf := make([]byte, 16, 96)
	buf[0] = icmpv6RA
	buf[4] = 64 // default hop limit
	binary.BigEndian.PutUint16(buf[6:8], c.RouterLifetime)

	if len(c.SrcMAC) == 6 {
		var opt [8]byte
		opt[0], opt[1] = raOptSrcMAC, 1
		copy(opt[2:8], c.SrcMAC)
		buf = append(buf, opt[:]...)
	}

	// Prefix Information Option (type 3, length 4 = 32 bytes)
	var pio [32]byte
	pio[0], pio[1] = raOptPrefixInfo, 4
	pio[2] = 64
	pio[3] = 0xC0 // L=1 (on-link) | A=1 (autonomous address-configuration)
	binary.BigEndian.PutUint32(pio[4:8], c.ValidLife)
	binary.BigEndian.PutUint32(pio[8:12], c.PreferredLife)
	p16 := c.Prefix.Masked().Addr().As16()
	copy(pio[16:32], p16[:])
	buf = append(buf, pio[:]...)

	// RDNSS Option (type 25)
	var dns6 []netip.Addr
	for _, a := range c.DNS {
		if a.Is6() {
			dns6 = append(dns6, a)
		}
	}
	if len(dns6) > 0 {
		rdnss := make([]byte, 8+16*len(dns6))
		rdnss[0] = raOptRDNSS
		rdnss[1] = byte(1 + 2*len(dns6)) // #nosec G115 -- small DNS count
		binary.BigEndian.PutUint32(rdnss[4:8], c.PreferredLife)
		for i, a := range dns6 {
			a16 := a.As16()
			copy(rdnss[8+16*i:8+16*(i+1)], a16[:])
		}
		buf = append(buf, rdnss...)
	}
	return buf, nil
}
