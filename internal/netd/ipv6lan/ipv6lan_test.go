//go:build !router

package ipv6lan

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestDHCPv6PDAndDelegate(t *testing.T) {
	xid := [3]byte{0x12, 0x34, 0x56}
	sol := EncodeSolicit(xid, []byte{0, 3, 0, 1, 1, 2, 3, 4, 5, 6}, 7, 56)
	if sol[0] != MsgSolicit {
		t.Fatalf("msg=%d", sol[0])
	}

	// Build synthetic Reply with ServerID + IA_PD(2001:db8:abcd::/56)
	pkt := []byte{MsgReply, xid[0], xid[1], xid[2]}
	pkt = appendOpt(pkt, OptServerID, []byte{0, 3, 0, 1, 9, 8, 7, 6, 5, 4})
	ia := make([]byte, 12)
	binary.BigEndian.PutUint32(ia[0:4], 7)
	p := make([]byte, 25)
	binary.BigEndian.PutUint32(p[0:4], 3600)
	binary.BigEndian.PutUint32(p[4:8], 7200)
	p[8] = 56
	ip := netip.MustParseAddr("2001:db8:abcd::").As16()
	copy(p[9:25], ip[:])
	ia = appendOpt(ia, OptIAPrefix, p)
	pkt = appendOpt(pkt, OptIAPD, ia)

	lease, err := ParseReply(pkt, xid)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Prefix.String() != "2001:db8:abcd::/56" || lease.Preferred != 3600 || lease.Valid != 7200 {
		t.Fatalf("lease=%+v", lease)
	}

	lan, gw, err := DelegateLANPrefix(lease.Prefix, 1)
	if err != nil {
		t.Fatal(err)
	}
	if lan.String() != "2001:db8:abcd:1::/64" || gw.String() != "2001:db8:abcd:1::1" {
		t.Fatalf("lan=%s gw=%s", lan, gw)
	}
}

func TestBuildRA(t *testing.T) {
	pkt, err := BuildRA(RAConfig{
		RouterLifetime: 1800,
		Prefix:         netip.MustParsePrefix("2001:db8:abcd:1::/64"),
		PreferredLife:  3600,
		ValidLife:      7200,
		DNS:            []netip.Addr{netip.MustParseAddr("2001:db8:abcd:1::1")},
		SrcMAC:         net.HardwareAddr{0x02, 0, 0, 0, 0, 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pkt[0] != icmpv6RA || len(pkt) != 16+8+32+24 {
		t.Fatalf("ra type=%d len=%d", pkt[0], len(pkt))
	}
}
