package nl

import (
	"encoding/binary"
	"fmt"
	"net/netip"

	"golang.org/x/sys/unix"
)

// family is the address family of an address.
func family(a netip.Addr) uint8 {
	if a.Is4() {
		return unix.AF_INET
	}
	return unix.AF_INET6
}

// AddrBody is the body of RTM_NEWADDR (struct ifaddrmsg, then IFA_LOCAL for IPv4 and IFA_ADDRESS).
// IPv6 addresses get IFA_F_NODAD, so a test does not wait for duplicate address detection.
func AddrBody(order binary.ByteOrder, index int32, p netip.Prefix) ([]byte, error) {
	if !p.IsValid() {
		return nil, fmt.Errorf("nl: invalid prefix %v", p)
	}
	a := p.Addr()
	head := make([]byte, 8)
	head[0] = family(a)
	head[1] = uint8(p.Bits())                // #nosec G115 -- 0..128 for a valid prefix
	order.PutUint32(head[4:], uint32(index)) // #nosec G115 -- the kernel's ifa_index
	if a.Is6() {
		head[2] = unix.IFA_F_NODAD
	}
	b := NewBuilder(order).Raw(head)
	if a.Is4() {
		b.Bytes(unix.IFA_LOCAL, a.AsSlice())
	} else {
		b.U32(unix.IFA_FLAGS, unix.IFA_F_NODAD)
	}
	b.Bytes(unix.IFA_ADDRESS, a.AsSlice())
	return b.Done()
}

// Route is one route to add: a destination, a gateway or an outgoing link, and a metric.
type Route struct {
	Dst    netip.Prefix
	Via    netip.Addr // invalid: a route on the link only
	Link   int32      // 0: the kernel finds the link from Via
	Metric uint32
}

// RouteBody is the body of RTM_NEWROUTE (struct rtmsg; main table, static, unicast).
func RouteBody(order binary.ByteOrder, r Route) ([]byte, error) {
	if !r.Dst.IsValid() {
		return nil, fmt.Errorf("nl: invalid route destination %v", r.Dst)
	}
	if r.Link < 0 {
		return nil, fmt.Errorf("nl: route link index %d is negative", r.Link)
	}
	head := make([]byte, 12)
	head[0] = family(r.Dst.Addr())
	head[1] = uint8(r.Dst.Bits()) // #nosec G115 -- 0..128 for a valid prefix
	head[4] = unix.RT_TABLE_MAIN
	head[5] = unix.RTPROT_STATIC
	head[6] = unix.RT_SCOPE_UNIVERSE
	if !r.Via.IsValid() {
		head[6] = unix.RT_SCOPE_LINK
	}
	head[7] = unix.RTN_UNICAST
	b := NewBuilder(order).Raw(head)
	if r.Dst.Bits() > 0 {
		b.Bytes(unix.RTA_DST, r.Dst.Addr().AsSlice())
	}
	if r.Via.IsValid() {
		b.Bytes(unix.RTA_GATEWAY, r.Via.AsSlice())
	}
	if r.Link != 0 {
		b.U32(unix.RTA_OIF, uint32(r.Link)) // #nosec G115 -- checked not negative above
	}
	if r.Metric != 0 {
		b.U32(unix.RTA_PRIORITY, r.Metric)
	}
	return b.Done()
}

// RouteInfo is what the test bed reads of a route.
type RouteInfo struct {
	Family uint8
	Dst    netip.Prefix
	Table  uint8
	Type   uint8
	Link   uint32
}

// ParseRoute reads an RTM_NEWROUTE message body.
func ParseRoute(order binary.ByteOrder, data []byte) (RouteInfo, error) {
	if len(data) < 12 {
		return RouteInfo{}, fmt.Errorf("%w: route message of %d bytes", errMalformed, len(data))
	}
	r := RouteInfo{Family: data[0], Table: data[4], Type: data[7]}
	attrs, err := ParseAttrs(order, data[12:])
	if err != nil {
		return RouteInfo{}, err
	}
	bits := int(data[1])
	r.Dst = netip.PrefixFrom(zeroAddr(r.Family), bits)
	for _, a := range attrs {
		switch a.Type {
		case unix.RTA_DST:
			if addr, ok := netip.AddrFromSlice(a.Value); ok {
				r.Dst = netip.PrefixFrom(addr, bits)
			}
		case unix.RTA_OIF:
			v, err := a.Uint32(order)
			if err != nil {
				return RouteInfo{}, err
			}
			r.Link = v
		}
	}
	return r, nil
}

func zeroAddr(fam uint8) netip.Addr {
	if fam == unix.AF_INET {
		return netip.IPv4Unspecified()
	}
	return netip.IPv6Unspecified()
}

// AddAddr adds an address to a link.
func (c *Conn) AddAddr(index int32, p netip.Prefix) error {
	body, err := AddrBody(c.order, index, p)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWADDR, FlagCreate|FlagExcl, body)
	return wrap("adding address "+p.String(), err)
}

// AddRoute adds a route; a route that exists already is EEXIST.
func (c *Conn) AddRoute(r Route) error {
	body, err := RouteBody(c.order, r)
	if err != nil {
		return err
	}
	_, err = c.Do(unix.RTM_NEWROUTE, FlagCreate|FlagExcl, body)
	return wrap("adding route to "+r.Dst.String(), err)
}

// Routes lists the routes of a family in every table.
func (c *Conn) Routes(fam uint8) ([]RouteInfo, error) {
	head := make([]byte, 12)
	head[0] = fam
	msgs, err := c.Dump(unix.RTM_GETROUTE, head)
	if err != nil {
		return nil, wrap("listing routes", err)
	}
	var out []RouteInfo
	for _, m := range msgs {
		if m.Type != unix.RTM_NEWROUTE {
			continue
		}
		r, err := ParseRoute(c.order, m.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}
