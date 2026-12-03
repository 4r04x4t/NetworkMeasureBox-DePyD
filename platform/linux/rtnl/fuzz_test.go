package rtnl

import (
	"net/netip"
	"testing"
)

// FuzzRtnlLink, FuzzRtnlAddr, FuzzRtnlRoute, FuzzRtnlRule (brief N-01 6.3): any message body
// decodes or fails, without panic.
func FuzzRtnlLink(f *testing.F) {
	f.Add(ifinfo(0, 1, 1, 0))
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = decodeLink(b) })
}

func FuzzRtnlAddr(f *testing.F) {
	b, _ := addrBody(2, netip.MustParsePrefix("192.0.2.1/24"), true)
	f.Add(b)
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = decodeAddr(b) })
}

func FuzzRtnlRoute(f *testing.F) {
	b, _ := routeBody(Route{Dst: netip.MustParsePrefix("2001:db8::/32"), Gateway: netip.MustParseAddr("2001:db8::1"), Link: 2})
	f.Add(b)
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = decodeRoute(b) })
}

func FuzzRtnlRule(f *testing.F) {
	b, _ := ruleBody(Rule{Family: afInet, Priority: 1000, Table: 150, From: netip.MustParsePrefix("192.0.2.0/24")})
	f.Add(b)
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = decodeRule(b) })
}
