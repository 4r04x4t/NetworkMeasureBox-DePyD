package rtnl

import (
	"context"
	"fmt"
	"net/netip"

	"golang.org/x/sys/unix"

	"nmb/platform"
	"nmb/platform/linux/nl"
)

// Route types and scopes (rtnetlink.h).
const (
	rtnUnicast     = 1
	rtnUnreachable = 7
	scopeUniverse  = 0
	scopeLink      = 253
	scopeNowhere   = 255 // RT_SCOPE_NOWHERE: a delete of any scope
	tableCompat    = 252 // RT_TABLE_COMPAT: the table is in RTA_TABLE
	frActToTbl     = 1   // FR_ACT_TO_TBL
	maxMTU         = 65535
	minMTU         = 68
)

func ifinfo(family uint8, index int32, flags, change uint32) []byte {
	b := make([]byte, ifinfoLen)
	b[0] = family
	order.PutUint32(b[4:], uint32(index)) // #nosec G115 -- an ifindex
	order.PutUint32(b[8:], flags)
	order.PutUint32(b[12:], change)
	return b
}

func rtmsg(family, dstLen, table, proto, scope, typ uint8) []byte {
	return []byte{family, dstLen, 0, 0, table, proto, scope, typ, 0, 0, 0, 0}
}

func tableByte(t uint32) uint8 {
	if t < 256 {
		return uint8(t)
	}
	return tableCompat
}

// bitsOf is a prefix's length, 0 for none.
func bitsOf(p netip.Prefix) uint8 {
	if !p.IsValid() {
		return 0
	}
	return uint8(p.Bits()) // #nosec G115 -- 0..128
}

// validName checks a link name by the kernel's rule (dev_valid_name): empty here means none.
func validName(s string) bool {
	if len(s) > maxNameBytes || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c == '/' || c == ':' || c >= 0x7f {
			return false
		}
	}
	return true
}

func invalid(op, reason string) error {
	return &platform.Error{Op: op, Object: "NETLINK_ROUTE", Code: "invalid", Reason: reason}
}

// do sends one write and waits for the kernel's acknowledgement (F04d-R06).
func (b *Backend) do(ctx context.Context, op string, typ, flags uint16, body []byte, berr error) error {
	if berr != nil {
		return invalid(op, berr.Error())
	}
	_, err := b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: typ, Flags: flags}, Data: body})
	return err
}

// LinkSetUp sets a link administratively up or down (idempotent).
func (b *Backend) LinkSetUp(ctx context.Context, index int32, up bool) error {
	if index <= 0 {
		return invalid("link set up", "link index")
	}
	var f uint32
	if up {
		f = iffUp
	}
	return b.do(ctx, "link set up", unix.RTM_NEWLINK, 0, ifinfo(0, index, f, iffUp), nil)
}

// LinkSetMTU sets a link's MTU (68-65535).
func (b *Backend) LinkSetMTU(ctx context.Context, index int32, mtu uint32) error {
	if index <= 0 || mtu < minMTU || mtu > maxMTU {
		return invalid("link set mtu", fmt.Sprintf("link %d mtu %d", index, mtu))
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(0, index, 0, 0)).Uint32(iflaMTU, mtu).Done()
	return b.do(ctx, "link set mtu", unix.RTM_NEWLINK, 0, body, err)
}

// LinkSetMAC sets a link's hardware address (a unicast, non-zero Ethernet address). Many drivers
// take a new address only while the link is down: the caller brings it down and up around it.
func (b *Backend) LinkSetMAC(ctx context.Context, index int32, mac [6]byte) error {
	if index <= 0 || mac == ([6]byte{}) || mac[0]&1 != 0 {
		return invalid("link set mac", fmt.Sprintf("link %d", index))
	}
	body, err := nl.NewBuilder(order).Raw(ifinfo(0, index, 0, 0)).Bytes(iflaAddress, mac[:]).Done()
	return b.do(ctx, "link set mac", unix.RTM_NEWLINK, 0, body, err)
}

func famOf(a netip.Addr) uint8 {
	if a.Is4() {
		return afInet
	}
	return afInet6
}

func addrBody(index int32, p netip.Prefix, proto bool) ([]byte, error) {
	if index <= 0 || !p.IsValid() || p.Addr().Zone() != "" {
		return nil, fmt.Errorf("address %v on link %d", p, index)
	}
	ip := p.Addr().Unmap()
	h := []byte{famOf(ip), uint8(p.Bits()), 0, 0, 0, 0, 0, 0} // #nosec G115 -- 0..128
	order.PutUint32(h[4:], uint32(index))                     // #nosec G115 -- an ifindex
	bl := nl.NewBuilder(order).Raw(h).Bytes(ifaLocal, ip.AsSlice()).Bytes(ifaAddress, ip.AsSlice())
	if proto {
		bl.Uint8(ifaProto, ProtoNMB)
	}
	return bl.Done()
}

// AddrAdd adds an address with its prefix (KF-0247: a prefix is required), marked with
// protocol 229. A kernel without IFA_PROTO refuses the attribute: the add is repeated without
// it (brief N-01 5.4; the address is then attributed by the caller's record).
func (b *Backend) AddrAdd(ctx context.Context, index int32, p netip.Prefix) error {
	body, err := addrBody(index, p, true)
	err = b.do(ctx, "address add", unix.RTM_NEWADDR, nl.FlagCreate|nl.FlagExcl, body, err)
	if isCode(err, "refused") {
		body, berr := addrBody(index, p, false)
		return b.do(ctx, "address add", unix.RTM_NEWADDR, nl.FlagCreate|nl.FlagExcl, body, berr)
	}
	return err
}

// AddrLease adds or replaces an address with lifetimes in seconds (0xffffffff: forever), so the
// kernel removes a leased address at its end even when nmb-netd is gone (brief N-05 4.2.4, B3).
// Marked with protocol 229 like AddrAdd, with the same retry for a kernel without IFA_PROTO.
func (b *Backend) AddrLease(ctx context.Context, index int32, p netip.Prefix, valid, preferred uint32) error {
	lease := func(proto bool) ([]byte, error) {
		body, err := addrBody(index, p, proto)
		if err != nil {
			return nil, err
		}
		ci := make([]byte, 16)
		order.PutUint32(ci[0:], min(preferred, valid))
		order.PutUint32(ci[4:], valid)
		return nl.NewBuilder(order).Raw(body).Bytes(ifaCacheinfo, ci).Done()
	}
	body, err := lease(true)
	err = b.do(ctx, "address lease", unix.RTM_NEWADDR, nl.FlagCreate|nl.FlagReplace, body, err)
	if isCode(err, "refused") {
		body, berr := lease(false)
		return b.do(ctx, "address lease", unix.RTM_NEWADDR, nl.FlagCreate|nl.FlagReplace, body, berr)
	}
	return err
}

// AddrDel deletes an address.
func (b *Backend) AddrDel(ctx context.Context, index int32, p netip.Prefix) error {
	body, err := addrBody(index, p, false)
	return b.do(ctx, "address delete", unix.RTM_DELADDR, 0, body, err)
}

func isCode(err error, code string) bool {
	pe, ok := err.(*platform.Error)
	return ok && pe.Code == code
}

// maxWriteHops bounds a multipath route NMB writes (two uplinks; room for a few more).
const maxWriteHops = 8

// routeBody encodes a route: a single path, or a multipath route of IPv4 next hops (Hops, each
// with its link and gateway; then Gateway and Link are empty; package GAPS-6 item 2). Only NMB's
// protocol is written.
func routeBody(r Route) ([]byte, error) {
	if !r.Dst.IsValid() || r.Dst.Addr().Zone() != "" || r.Link < 0 || !hopsOK(r) {
		return nil, fmt.Errorf("route %v", r.Dst)
	}
	fam := famOf(r.Dst.Addr())
	if r.Gateway.IsValid() && famOf(r.Gateway) != fam {
		return nil, fmt.Errorf("gateway %v for %v", r.Gateway, r.Dst)
	}
	typ, scope := uint8(rtnUnicast), uint8(scopeUniverse)
	if r.Type == rtnUnreachable {
		typ = rtnUnreachable
	} else if !r.Gateway.IsValid() && len(r.Hops) == 0 {
		scope = scopeLink // a multipath route's gateways are in its hops: universe
	}
	table := r.Table
	if table == 0 {
		table = TableMain
	}
	bl := nl.NewBuilder(order).Raw(rtmsg(fam, uint8(r.Dst.Bits()), tableByte(table), ProtoNMB, scope, typ)). // #nosec G115 -- 0..128
															Uint32(rtaTable, table).Uint32(rtaPriority, r.Metric)
	if r.Dst.Bits() > 0 {
		bl.Bytes(rtaDst, r.Dst.Masked().Addr().AsSlice())
	}
	if r.Gateway.IsValid() {
		bl.Bytes(rtaGateway, r.Gateway.AsSlice())
	}
	if r.Link > 0 {
		bl.Uint32(rtaOIF, uint32(r.Link)) // #nosec G115 -- positive
	}
	if len(r.Hops) > 0 {
		bl.Bytes(rtaMultipath, hopsBody(r.Hops))
	}
	return bl.Done()
}

// hopsOK: no hops, or 2..maxWriteHops IPv4 hops of a route with no gateway or link of its own,
// each with a link and an IPv4 gateway.
func hopsOK(r Route) bool {
	if len(r.Hops) == 0 {
		return true
	}
	if len(r.Hops) < 2 || len(r.Hops) > maxWriteHops || r.Gateway.IsValid() || r.Link != 0 || !r.Dst.Addr().Is4() {
		return false
	}
	for _, h := range r.Hops {
		if h.Link <= 0 || !h.Gateway.Is4() {
			return false
		}
	}
	return true
}

// hopsBody is the rtnexthop list of RTA_MULTIPATH: {len, flags, hops (Hop.Weight: weight - 1), ifindex}
// and the hop's RTA_GATEWAY, each padded to 4 bytes.
func hopsBody(hops []Hop) []byte {
	var b []byte
	for _, h := range hops {
		const n = nhLen + 4 + 4 // the header, then RTA_GATEWAY {len 8, type 5, IPv4}
		e := make([]byte, n)
		order.PutUint16(e[0:], n)
		e[3] = h.Weight
		order.PutUint32(e[4:], uint32(h.Link)) // #nosec G115 -- positive (hopsOK)
		order.PutUint16(e[8:], 8)
		order.PutUint16(e[10:], rtaGateway)
		copy(e[12:], h.Gateway.AsSlice())
		b = append(b, e...)
	}
	return b
}

// RouteAdd adds a route with protocol 229; one that exists is exists.
func (b *Backend) RouteAdd(ctx context.Context, r Route) error {
	body, err := routeBody(r)
	return b.do(ctx, "route add", unix.RTM_NEWROUTE, nl.FlagCreate|nl.FlagExcl, body, err)
}

// RouteReplace adds or replaces a route with protocol 229 (one route per key, NF-N01-5).
func (b *Backend) RouteReplace(ctx context.Context, r Route) error {
	body, err := routeBody(r)
	return b.do(ctx, "route replace", unix.RTM_NEWROUTE, nl.FlagCreate|nl.FlagReplace, body, err)
}

// RouteDelete deletes NMB's route of the exact selector. A foreign route is deleted only with
// foreign set and its own protocol in r.Protocol (F04d-R07, Q6); the selector carries no flags.
func (b *Backend) RouteDelete(ctx context.Context, r Route, foreign bool) error {
	multi := len(r.Hops) > 0
	if multi { // a multipath route is deleted by its key alone (table, destination, metric)
		r.Hops = nil
	}
	body, err := routeBody(r)
	if err == nil && multi {
		body[6] = scopeNowhere // any scope: the key's route whatever its next hops
	}
	if err == nil && foreign {
		if r.Protocol == ProtoNMB || r.Protocol == 0 {
			return invalid("route delete", "a foreign route needs its protocol")
		}
		body[5] = r.Protocol
	}
	return b.do(ctx, "route delete", unix.RTM_DELROUTE, 0, body, err)
}

func ruleBody(r Rule) ([]byte, error) {
	fam := r.Family
	if fam != afInet && fam != afInet6 || r.Table == 0 {
		return nil, fmt.Errorf("rule family %d table %d", fam, r.Table)
	}
	if !validName(r.IIF) || !validName(r.OIF) {
		return nil, fmt.Errorf("rule link names %q %q", r.IIF, r.OIF)
	}
	h := []byte{fam, bitsOf(r.To), bitsOf(r.From), 0, tableByte(r.Table), 0, 0, frActToTbl, 0, 0, 0, 0}
	bl := nl.NewBuilder(order).Raw(h).Uint32(fraPriority, r.Priority).Uint32(fraTable, r.Table).Uint8(fraProtocol, ProtoNMB)
	for _, p := range []struct {
		typ uint16
		v   netip.Prefix
	}{{fraSrc, r.From}, {fraDst, r.To}} {
		if p.v.IsValid() {
			if famOf(p.v.Addr()) != fam {
				return nil, fmt.Errorf("rule prefix %v for family %d", p.v, fam)
			}
			bl.Bytes(p.typ, p.v.Masked().Addr().AsSlice())
		}
	}
	if r.IIF != "" {
		bl.String(fraIifname, r.IIF)
	}
	if r.OIF != "" {
		bl.String(fraOifname, r.OIF)
	}
	if r.HasMark {
		bl.Uint32(fraFwmark, r.FwMark)
	}
	return bl.Done()
}

// RuleAdd adds a rule with protocol 229 (priorities 1000-1099 are NMB's, brief N-01 3.4).
func (b *Backend) RuleAdd(ctx context.Context, r Rule) error {
	body, err := ruleBody(r)
	return b.do(ctx, "rule add", unix.RTM_NEWRULE, nl.FlagCreate|nl.FlagExcl, body, err)
}

// RuleDelete deletes NMB's rule of the exact selector.
func (b *Backend) RuleDelete(ctx context.Context, r Rule) error {
	body, err := ruleBody(r)
	return b.do(ctx, "rule delete", unix.RTM_DELRULE, 0, body, err)
}
