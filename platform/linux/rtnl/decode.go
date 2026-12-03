package rtnl

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"

	"nmb/platform/linux/nl"
)

// Fixed header sizes (linux/rtnetlink.h, if_addr.h, fib_rules.h).
const (
	ifinfoLen = 16 // struct ifinfomsg
	ifaddrLen = 8  // struct ifaddrmsg
	rtmsgLen  = 12 // struct rtmsg
	ruleLen   = 12 // struct fib_rule_hdr
	nhLen     = 8  // struct rtnexthop
	stats64   = 8 * 8
	cacheInfo = 16 // struct ifa_cacheinfo
	iffUp     = 0x1
)

// Attribute types used here (linux/if_link.h, if_addr.h, rtnetlink.h, fib_rules.h).
const (
	iflaAddress    = 1
	iflaIfname     = 3
	iflaMTU        = 4
	iflaLink       = 5
	iflaMaster     = 10
	iflaOperstate  = 16
	iflaLinkinfo   = 18
	iflaIfalias    = 20
	iflaStats64    = 23
	iflaCarrier    = 33
	iflaPermAddr   = 54
	iflaParentDev  = 56
	iflaInfoKind   = 1
	iflaInfoSKind  = 4
	ifaAddress     = 1
	ifaLocal       = 2
	ifaLabel       = 3
	ifaCacheinfo   = 6
	ifaFlags       = 8
	ifaProto       = 11
	rtaDst         = 1
	rtaOIF         = 4
	rtaGateway     = 5
	rtaPriority    = 6
	rtaPrefsrc     = 7
	rtaMultipath   = 9
	rtaTable       = 15
	rtaPref        = 20
	fraDst         = 1
	fraSrc         = 2
	fraIifname     = 3
	fraPriority    = 6
	fraFwmark      = 10
	fraTable       = 15
	fraOifname     = 17
	fraProtocol    = 21
	maxNameBytes   = 15 // IFNAMSIZ less its NUL
	maxAliasBytes  = 128
	maxHopsInRoute = 256
)

var order = binary.NativeEndian

func i32(b []byte) int32 { return int32(order.Uint32(b)) } // #nosec G115 -- the kernel's int

// u32 reads a 4-byte attribute; a wrong size is malformed.
func u32(a nl.Attr) (uint32, error) { return a.Uint32() }

func decodeLink(data []byte) (Link, error) {
	if len(data) < ifinfoLen {
		return Link{}, fmt.Errorf("%w: ifinfomsg of %d bytes", nl.ErrMalformed, len(data))
	}
	l := Link{ARPType: order.Uint16(data[2:]), Index: i32(data[4:]), Flags: order.Uint32(data[8:])}
	attrs, err := nl.ParseAttrs(order, data[ifinfoLen:])
	if err != nil {
		return Link{}, err
	}
	for _, a := range attrs {
		if err := l.set(a); err != nil {
			return Link{}, err
		}
	}
	if l.Index <= 0 || l.Name == "" || len(l.Name) > maxNameBytes {
		return Link{}, fmt.Errorf("%w: link index %d name %q", nl.ErrMalformed, l.Index, l.Name)
	}
	return l, nil
}

func (l *Link) set(a nl.Attr) error {
	var err error
	switch a.Type {
	case iflaIfname:
		l.Name = a.String()
	case iflaAddress:
		l.MAC = net.HardwareAddr(append([]byte(nil), a.Data...))
	case iflaPermAddr:
		l.PermMAC = net.HardwareAddr(append([]byte(nil), a.Data...))
	case iflaMTU:
		l.MTU, err = u32(a)
	case iflaLink:
		var v uint32
		v, err = u32(a)
		l.Parent = int32(v) // #nosec G115 -- an ifindex
	case iflaMaster:
		var v uint32
		v, err = u32(a)
		l.Master = int32(v) // #nosec G115 -- an ifindex
	case iflaOperstate:
		l.OperState, err = a.Uint8()
	case iflaCarrier:
		var v uint8
		v, err = a.Uint8()
		l.Carrier, l.HasCarrier = v != 0, err == nil
	case iflaIfalias:
		l.Alias = clipString(a.String(), maxAliasBytes)
	case iflaParentDev:
		l.ParentDev = clipString(a.String(), maxAliasBytes)
	case iflaLinkinfo:
		err = l.setInfo(a)
	case iflaStats64:
		l.Stats, err = decodeStats(a.Data)
		l.HasStats = err == nil
	}
	return err
}

func (l *Link) setInfo(a nl.Attr) error {
	inner, err := a.Attrs()
	if err != nil {
		return err
	}
	if k, ok := nl.Find(inner, iflaInfoKind); ok {
		l.Kind = clipString(k.String(), maxNameBytes)
	}
	if k, ok := nl.Find(inner, iflaInfoSKind); ok {
		l.SlaveKind = clipString(k.String(), maxNameBytes)
	}
	return nil
}

// decodeStats reads rtnl_link_stats64 field by field (payloads are only 4-byte aligned). The
// kernel's struct has grown over time: at least the first eight counters must be there.
func decodeStats(b []byte) (Counters, error) {
	if len(b) < stats64 {
		return Counters{}, fmt.Errorf("%w: stats64 of %d bytes", nl.ErrMalformed, len(b))
	}
	f := func(i int) uint64 { return order.Uint64(b[8*i:]) }
	return Counters{RxPackets: f(0), TxPackets: f(1), RxBytes: f(2), TxBytes: f(3),
		RxErrors: f(4), TxErrors: f(5), RxDropped: f(6), TxDropped: f(7)}, nil
}

func clipString(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ipOf reads an address attribute of the family.
func ipOf(fam uint8, a nl.Attr) (netip.Addr, error) {
	want := 4
	if fam == afInet6 {
		want = 16
	}
	ip, ok := netip.AddrFromSlice(a.Data)
	if !ok || len(a.Data) != want {
		return netip.Addr{}, fmt.Errorf("%w: address of %d bytes for family %d", nl.ErrMalformed, len(a.Data), fam)
	}
	return ip, nil
}

// Address families.
const (
	afInet  = 2
	afInet6 = 10
)

func prefixOf(fam, bits uint8, a nl.Attr) (netip.Prefix, error) {
	ip, err := ipOf(fam, a)
	if err != nil {
		return netip.Prefix{}, err
	}
	p, err := ip.Prefix(int(bits))
	if err != nil || int(bits) > ip.BitLen() {
		return netip.Prefix{}, fmt.Errorf("%w: prefix length %d", nl.ErrMalformed, bits)
	}
	return netip.PrefixFrom(ip, p.Bits()), nil
}

func decodeAddr(data []byte) (Addr, error) {
	if len(data) < ifaddrLen {
		return Addr{}, fmt.Errorf("%w: ifaddrmsg of %d bytes", nl.ErrMalformed, len(data))
	}
	fam, bits := data[0], data[1]
	ad := Addr{Flags: uint32(data[2]), Scope: data[3], Link: i32(data[4:])}
	attrs, err := nl.ParseAttrs(order, data[ifaddrLen:])
	if err != nil {
		return Addr{}, err
	}
	// IFA_LOCAL is the link's own address on a point-to-point link; IFA_ADDRESS the peer there.
	addr, ok := nl.Find(attrs, ifaLocal)
	if !ok {
		if addr, ok = nl.Find(attrs, ifaAddress); !ok {
			return Addr{}, fmt.Errorf("%w: address without IFA_ADDRESS", nl.ErrMalformed)
		}
	}
	if ad.Prefix, err = prefixOf(fam, bits, addr); err != nil {
		return Addr{}, err
	}
	return ad, ad.setAttrs(attrs)
}

func (a *Addr) setAttrs(attrs []nl.Attr) error {
	var err error
	for _, at := range attrs {
		switch at.Type {
		case ifaFlags:
			a.Flags, err = u32(at)
		case ifaLabel:
			a.Label = clipString(at.String(), maxNameBytes)
		case ifaProto:
			a.Proto, err = at.Uint8()
		case ifaCacheinfo:
			if len(at.Data) < cacheInfo {
				return fmt.Errorf("%w: ifa_cacheinfo of %d bytes", nl.ErrMalformed, len(at.Data))
			}
			a.Preferred, a.Valid = order.Uint32(at.Data), order.Uint32(at.Data[4:])
		}
		if err != nil {
			return err
		}
	}
	return nil
}
