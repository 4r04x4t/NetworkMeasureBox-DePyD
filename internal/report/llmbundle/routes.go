//go:build !router

package llmbundle

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// The kernel's routing table (Python ran "ip route show"): /proc/net/route and
// /proc/net/ipv6_route, read and written as "destination via gateway dev link metric n".

const (
	pathRoute4   = "/proc/net/route"
	pathRoute6   = "/proc/net/ipv6_route"
	maxRoutes    = 200
	route4Fields = 8
	route6Fields = 10
	flagGateway  = 0x2
)

// routes is the table as text, the IPv4 default route's link and gateway.
type routes struct {
	lines       []string
	defaultLink string
	gateway4    netip.Addr
	err         error
}

func readRoutes(f Files) routes {
	var r routes
	b4, err4 := f.Read(pathRoute4, fileMax)
	if err4 == nil {
		r.lines, r.defaultLink, r.gateway4 = routes4(b4)
	}
	b6, err6 := f.Read(pathRoute6, fileMax)
	if err6 == nil {
		r.lines = append(r.lines, routes6(b6)...)
	}
	if err4 != nil && err6 != nil {
		r.err = err4
	}
	return r
}

// addr4 is a /proc/net/route address: eight hex digits of the kernel's value in host order.
func addr4(s string) (netip.Addr, bool) {
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return netip.Addr{}, false
	}
	var b [4]byte
	binary.NativeEndian.PutUint32(b[:], uint32(v))
	return netip.AddrFrom4(b), true
}

// routes4 reads /proc/net/route: Iface Destination Gateway Flags RefCnt Use Metric Mask ...
func routes4(b []byte) (lines []string, link string, gw netip.Addr) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() && len(lines) < maxRoutes {
		f := strings.Fields(sc.Text())
		if len(f) < route4Fields || f[0] == "Iface" {
			continue
		}
		dst, ok1 := addr4(f[1])
		via, ok2 := addr4(f[2])
		mask, ok3 := addr4(f[7])
		flags, err := strconv.ParseUint(f[3], 16, 16)
		if !ok1 || !ok2 || !ok3 || err != nil {
			continue
		}
		p := netip.PrefixFrom(dst, onesOf(mask.AsSlice()))
		lines = append(lines, routeLine(p, via, flags&flagGateway != 0, f[0], f[6]))
		if p.Bits() == 0 && link == "" {
			link, gw = f[0], via
		}
	}
	return lines, link, gw
}

// onesOf counts the leading one bits of a netmask.
func onesOf(b []byte) int {
	n := 0
	for _, x := range b {
		for i := 7; i >= 0 && x&(1<<i) != 0; i-- {
			n++
		}
		if x != 0xff {
			break
		}
	}
	return n
}

// routes6 reads /proc/net/ipv6_route: dst plen src splen nexthop metric refcnt use flags iface.
func routes6(b []byte) []string {
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() && len(lines) < maxRoutes {
		f := strings.Fields(sc.Text())
		if len(f) < route6Fields || f[9] == "lo" {
			continue
		}
		dst, ok1 := addr6(f[0])
		via, ok2 := addr6(f[4])
		plen, err1 := strconv.ParseUint(f[1], 16, 8)
		metric, err2 := strconv.ParseUint(f[5], 16, 32)
		if !ok1 || !ok2 || err1 != nil || err2 != nil || plen > 128 {
			continue
		}
		lines = append(lines, routeLine(netip.PrefixFrom(dst, int(plen)), via, !via.IsUnspecified(), f[9], strconv.FormatUint(metric, 10)))
	}
	return lines
}

func addr6(s string) (netip.Addr, bool) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 16 {
		return netip.Addr{}, false
	}
	return netip.AddrFrom16([16]byte(b)), true
}

func routeLine(p netip.Prefix, via netip.Addr, gw bool, link, metric string) string {
	dst := p.String()
	if p.Bits() == 0 {
		dst = "default"
	}
	s := dst
	if gw {
		s += " via " + via.String()
	}
	return fmt.Sprintf("%s dev %s metric %s", s, flat(link), flat(metric))
}

func writeRoutes(_ context.Context, in *input) ([]string, error) {
	if in.routes.err != nil {
		return nil, in.routes.err
	}
	return fenced("text", strings.Join(in.routes.lines, "\n")), nil
}

// gatewayOf is the local gateway: the history's Local Gateway target, else the IPv4 default
// route's gateway; invalid when neither is known.
func gatewayOf(in *input) netip.Addr {
	for _, t := range in.hist.Targets {
		if a, err := netip.ParseAddr(t.Addr); err == nil && t.Role == roleGateway {
			return a
		}
	}
	if in.routes.gateway4.IsValid() && !in.routes.gateway4.IsUnspecified() {
		return in.routes.gateway4
	}
	return netip.Addr{}
}
