package rtnl

import (
	"fmt"
	"net/netip"

	"nmb/platform/linux/nl"
)

func decodeRoute(data []byte) (Route, error) {
	if len(data) < rtmsgLen {
		return Route{}, fmt.Errorf("%w: rtmsg of %d bytes", nl.ErrMalformed, len(data))
	}
	r := Route{Family: data[0], Table: uint32(data[4]), Protocol: data[5], Scope: data[6], Type: data[7],
		Flags: order.Uint32(data[8:])}
	if r.Family != afInet && r.Family != afInet6 {
		return Route{}, fmt.Errorf("%w: route family %d", nl.ErrMalformed, r.Family)
	}
	attrs, err := nl.ParseAttrs(order, data[rtmsgLen:])
	if err != nil {
		return Route{}, err
	}
	r.Dst = netip.PrefixFrom(zeroAddr(r.Family), 0)
	if a, ok := nl.Find(attrs, rtaDst); ok {
		if r.Dst, err = prefixOf(r.Family, data[1], a); err != nil {
			return Route{}, err
		}
	}
	return r, r.setAttrs(attrs)
}

func zeroAddr(fam uint8) netip.Addr {
	if fam == afInet6 {
		return netip.IPv6Unspecified()
	}
	return netip.IPv4Unspecified()
}

func (r *Route) setAttrs(attrs []nl.Attr) error {
	var err error
	for _, a := range attrs {
		switch a.Type {
		case rtaTable:
			r.Table, err = u32(a)
		case rtaOIF:
			var v uint32
			v, err = u32(a)
			r.Link = int32(v) // #nosec G115 -- an ifindex
		case rtaGateway:
			r.Gateway, err = ipOf(r.Family, a)
		case rtaPrefsrc:
			r.PrefSrc, err = ipOf(r.Family, a)
		case rtaPriority:
			r.Metric, err = u32(a)
		case rtaPref:
			r.Pref, err = a.Uint8()
		case rtaMultipath:
			r.Hops, err = decodeHops(r.Family, a.Data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// decodeHops reads the rtnexthop list of RTA_MULTIPATH (NF-N01-3).
func decodeHops(fam uint8, b []byte) ([]Hop, error) {
	var hops []Hop
	for len(b) > 0 {
		if len(b) < nhLen || len(hops) >= maxHopsInRoute {
			return nil, fmt.Errorf("%w: next hop list", nl.ErrMalformed)
		}
		n := int(order.Uint16(b))
		if n < nhLen || n > len(b) {
			return nil, fmt.Errorf("%w: next hop of %d bytes with %d left", nl.ErrMalformed, n, len(b))
		}
		h := Hop{Flags: uint32(b[2]), Weight: b[3], Link: i32(b[4:])}
		attrs, err := nl.ParseAttrs(order, b[nhLen:n])
		if err != nil {
			return nil, err
		}
		if g, ok := nl.Find(attrs, rtaGateway); ok {
			if h.Gateway, err = ipOf(fam, g); err != nil {
				return nil, err
			}
		}
		hops = append(hops, h)
		next := (n + 3) &^ 3
		if next >= len(b) {
			break
		}
		b = b[next:]
	}
	return hops, nil
}

func decodeRule(data []byte) (Rule, error) {
	if len(data) < ruleLen {
		return Rule{}, fmt.Errorf("%w: fib_rule_hdr of %d bytes", nl.ErrMalformed, len(data))
	}
	r := Rule{Family: data[0], Table: uint32(data[4]), Action: data[7]}
	if r.Family != afInet && r.Family != afInet6 {
		return Rule{}, fmt.Errorf("%w: rule family %d", nl.ErrMalformed, r.Family)
	}
	attrs, err := nl.ParseAttrs(order, data[ruleLen:])
	if err != nil {
		return Rule{}, err
	}
	for _, a := range attrs {
		if err := r.set(a, data[1], data[2]); err != nil {
			return Rule{}, err
		}
	}
	return r, nil
}

func (r *Rule) set(a nl.Attr, dstLen, srcLen uint8) error {
	var err error
	switch a.Type {
	case fraPriority:
		r.Priority, err = u32(a)
	case fraTable:
		r.Table, err = u32(a)
	case fraSrc:
		r.From, err = prefixOf(r.Family, srcLen, a)
	case fraDst:
		r.To, err = prefixOf(r.Family, dstLen, a)
	case fraIifname:
		r.IIF = clipString(a.String(), maxNameBytes)
	case fraOifname:
		r.OIF = clipString(a.String(), maxNameBytes)
	case fraFwmark:
		r.FwMark, err = u32(a)
		r.HasMark = err == nil
	case fraProtocol:
		r.Protocol, err = a.Uint8()
	}
	return err
}
