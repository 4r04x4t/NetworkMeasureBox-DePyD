// Package rtnl is the generic Linux backend of platform Net (F-04d 4.1; brief N-01 5.1, part
// N-01b): links, addresses, routes and rules read and written over rtnetlink with the codec of
// platform/linux/nl, events kept in a snapshot that is read again after a lost event, link
// counters with reset detection, and checkpoints of the objects NMB owns.
//
// NMB marks what it creates with protocol 229 (routes, rules, and addresses where the kernel
// has IFA_PROTO) and changes only those unless a caller names a foreign object by its full
// selector (F04d-R07). Reads need no capability; writes need CAP_NET_ADMIN and fail with
// permission without it. No tool is run (REQ-RM-1263, REQ-RM-1414).
package rtnl

import (
	"net"
	"net/netip"
)

// ProtoNMB is the route, rule and address protocol of the objects NMB creates (brief N-01 11).
const ProtoNMB = 229

// Route tables the snapshot keeps: main and NMB's policy tables 150-159 (brief N-01 5.3); a
// foreign table (a VPN's) is never dumped.
const (
	TableMain     = 254
	TablePolicyLo = 150
	TablePolicyHi = 159
)

// Link is what the kernel says of one link (F-04d 4.1.1). Values the kernel did not send are
// zero with their Has flag false, never filled in.
type Link struct {
	Index      int32
	Name       string
	Kind       string // IFLA_INFO_KIND; "" for a physical link
	SlaveKind  string // IFLA_INFO_SLAVE_KIND: "bridge", "bond" for a port
	ARPType    uint16
	Flags      uint32 // IFF_*
	MAC        net.HardwareAddr
	PermMAC    net.HardwareAddr // IFLA_PERM_ADDRESS, nil when not sent
	MTU        uint32
	Carrier    bool
	HasCarrier bool
	OperState  uint8 // IF_OPER_*
	Master     int32 // 0: none
	Parent     int32 // IFLA_LINK; 0: none
	ParentDev  string
	Alias      string
	Stats      Counters
	HasStats   bool
}

// AdminUp reports IFF_UP.
func (l Link) AdminUp() bool { return l.Flags&iffUp != 0 }

// Owned reports whether NMB made the link (alias "nmb:<role>").
func (l Link) Owned() bool { return len(l.Alias) > 4 && l.Alias[:4] == "nmb:" }

// Counters are the 64-bit counters of a link (rtnl_link_stats64, F-04d 4.1.5).
type Counters struct {
	RxPackets, TxPackets, RxBytes, TxBytes   uint64
	RxErrors, TxErrors, RxDropped, TxDropped uint64
}

// Address flags of F-04d 4.1.3 (if_addr.h IFA_F_*).
const (
	AddrTemporary   = 0x01
	AddrNoDAD       = 0x02
	AddrOptimistic  = 0x04
	AddrDADFailed   = 0x08
	AddrDeprecated  = 0x20
	AddrTentative   = 0x40
	AddrPermanent   = 0x80
	AddrMngTmpAddr  = 0x100
	AddrNoPrefixRte = 0x200
)

// Addr is one address of a link.
type Addr struct {
	Link      int32
	Prefix    netip.Prefix
	Scope     uint8
	Flags     uint32
	Label     string
	Valid     uint32 // seconds; 0xffffffff forever; 0 when not sent
	Preferred uint32
	Proto     uint8 // IFA_PROTO; 0 when the kernel has none or the address has none
}

// Dynamic reports an address with a lifetime (a DHCP client's or SLAAC).
func (a Addr) Dynamic() bool { return a.Valid != 0 && a.Valid != forever }

const forever = 0xffffffff

// Usable reports whether the address can carry a measurement (F-04d 4.1.3
// LinkHasUsableAddress; brief N-01 3.2, NF-N01-1): IPv4 not link-local; IPv6 global, not
// tentative, not failed duplicate detection, not deprecated.
func (a Addr) Usable() bool {
	ip := a.Prefix.Addr()
	switch {
	case ip.IsLinkLocalUnicast(), ip.IsLoopback(), ip.IsMulticast(), ip.IsUnspecified():
		return false
	case ip.Is4():
		return true
	}
	return a.Flags&(AddrTentative|AddrDADFailed|AddrDeprecated) == 0
}

// Route next-hop flags (rtnetlink.h RTNH_F_*).
const (
	RouteDead     = 0x01
	RouteOnlink   = 0x04
	RouteLinkDown = 0x10
)

// Hop is one next hop of a multipath route.
type Hop struct {
	Link    int32
	Gateway netip.Addr
	Flags   uint32
	Weight  uint8 // rtnh_hops
}

// Route is one route (F-04d 4.1.3).
type Route struct {
	Family   uint8
	Table    uint32
	Dst      netip.Prefix // 0.0.0.0/0 or ::/0 for a default route
	Gateway  netip.Addr
	Link     int32
	Metric   uint32
	Protocol uint8
	Scope    uint8
	Type     uint8
	Flags    uint32 // RTNH_F_* of a single-path route
	PrefSrc  netip.Addr
	Pref     uint8 // RTA_PREF (IPv6 router preference); 0 when not sent
	Hops     []Hop // a multipath route (NF-N01-3); then Gateway and Link are empty
}

// Default reports a default route.
func (r Route) Default() bool { return r.Dst.Bits() == 0 }

// Owned reports protocol 229.
func (r Route) Owned() bool { return r.Protocol == ProtoNMB }

// Rule is one policy routing rule (F-04d 4.1.3).
type Rule struct {
	Family   uint8
	Priority uint32
	From     netip.Prefix // zero: any
	To       netip.Prefix
	IIF, OIF string
	Table    uint32
	FwMark   uint32
	HasMark  bool
	Action   uint8
	Protocol uint8
}

// Owned reports protocol 229.
func (r Rule) Owned() bool { return r.Protocol == ProtoNMB }
