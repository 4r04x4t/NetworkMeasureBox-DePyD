package rtnl

import (
	"net/netip"
	"testing"

	"nmb/platform/linux/nl"
)

// T-N01-20, REQ-RM-1181, NF-N01-1: link-local IPv6 and IPv4 are no usable address; tentative,
// failed and deprecated IPv6 neither; a global IPv6 and a plain IPv4 are.
func TestUsableAddress(t *testing.T) {
	// Link-local values are built from bytes: the test-literal rule allows reserved ones only.
	linkLocal6 := netip.PrefixFrom(netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}), 64).String()
	linkLocal4 := netip.PrefixFrom(netip.AddrFrom4([4]byte{169, 254, 3, 4}), 16).String()
	cases := []struct {
		p     string
		flags uint32
		want  bool
	}{
		{linkLocal6, 0, false},
		{linkLocal4, 0, false},
		{"2001:db8::1/64", AddrTentative, false},
		{"2001:db8::1/64", AddrDADFailed, false},
		{"2001:db8::1/64", AddrDeprecated, false},
		{"2001:db8::1/64", AddrTemporary, true},
		{"2001:db8::1/64", 0, true},
		{"192.0.2.1/24", 0, true},
		{"127.0.0.1/8", 0, false},
	}
	for _, c := range cases {
		a := Addr{Prefix: netip.MustParsePrefix(c.p), Flags: c.flags}
		if a.Usable() != c.want {
			t.Errorf("%s flags %#x: usable %v", c.p, c.flags, !c.want)
		}
	}
}

// T-N01-15, KF-0497: a counter lower than the previous read is a reset; equal or higher is not.
func TestCountersReset(t *testing.T) {
	b := &Backend{last: map[int32]Counters{}}
	if r := b.track(2, Counters{RxBytes: 1<<64 - 10}); r.Reset {
		t.Error("first read is a reset")
	}
	if r := b.track(2, Counters{RxBytes: 1<<64 - 1}); r.Reset {
		t.Error("growth near 2^64 is a reset")
	}
	if r := b.track(2, Counters{RxBytes: 5}); !r.Reset {
		t.Error("a lower value is no reset")
	}
}

// NF-N01-3: a multipath route keeps every next hop with its flags; a dead link-down hop is seen.
func TestMultipathDecoded(t *testing.T) {
	hop := func(link int32, gw string, flags uint8) []byte {
		attrs, _ := nl.NewBuilder(order).Bytes(rtaGateway, netip.MustParseAddr(gw).AsSlice()).Done()
		h := make([]byte, nhLen)
		order.PutUint16(h, uint16(nhLen+len(attrs))) // #nosec G115 -- a few bytes
		h[2] = flags
		order.PutUint32(h[4:], uint32(link)) // #nosec G115 -- a small ifindex
		return append(h, attrs...)
	}
	mp := append(hop(2, "192.0.2.1", 0), hop(3, "198.51.100.1", RouteDead|RouteLinkDown)...)
	body, _ := nl.NewBuilder(order).Raw(rtmsg(afInet, 0, TableMain, 3, 0, rtnUnicast)).Bytes(rtaMultipath, mp).Done()
	r, err := decodeRoute(body)
	if err != nil || !r.Default() || len(r.Hops) != 2 || r.Hops[1].Flags != RouteDead|RouteLinkDown || r.Hops[1].Link != 3 {
		t.Fatalf("%+v %v", r, err)
	}
}

// The writers refuse what the kernel must never get: a route without prefix, a gateway of the
// other family, a rule naming a link with a slash, an MTU out of range.
func TestWritersValidate(t *testing.T) {
	if _, err := routeBody(Route{Dst: netip.MustParsePrefix("192.0.2.0/24"), Gateway: netip.MustParseAddr("2001:db8::1")}); err == nil {
		t.Error("mixed-family route encoded")
	}
	if _, err := routeBody(Route{}); err == nil {
		t.Error("route without prefix encoded")
	}
	if _, err := ruleBody(Rule{Family: afInet, Table: 150, IIF: "a/b"}); err == nil {
		t.Error("rule with a bad link name encoded")
	}
	body, err := routeBody(Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Gateway: netip.MustParseAddr("192.0.2.1"), Metric: 50})
	if err != nil || body[5] != ProtoNMB {
		t.Errorf("route protocol %d %v", body[5], err)
	}
}

// A multipath route NMB writes reads back as the same hops (GAPS-6 item 2).
func TestMultipathRoundTrip(t *testing.T) {
	r := Route{Dst: netip.MustParsePrefix("0.0.0.0/0"), Metric: 10, Hops: []Hop{
		{Link: 2, Gateway: netip.MustParseAddr("192.0.2.1")}, {Link: 3, Gateway: netip.MustParseAddr("198.51.100.1"), Weight: 1}}}
	body, err := routeBody(r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeRoute(body)
	if err != nil || len(got.Hops) != 2 || got.Hops[0] != r.Hops[0] || got.Hops[1] != r.Hops[1] || got.Metric != 10 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []Route{
		{Dst: r.Dst, Hops: r.Hops[:1]},
		{Dst: r.Dst, Link: 2, Hops: r.Hops},
		{Dst: r.Dst, Hops: []Hop{r.Hops[0], {Link: 0, Gateway: r.Hops[1].Gateway}}},
		{Dst: netip.MustParsePrefix("::/0"), Hops: r.Hops},
	} {
		if _, err := routeBody(bad); err == nil {
			t.Errorf("bad multipath encoded: %+v", bad)
		}
	}
}
