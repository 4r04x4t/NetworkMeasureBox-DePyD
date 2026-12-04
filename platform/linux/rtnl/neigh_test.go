package rtnl

import (
	"net/netip"
	"testing"

	"nmb/platform/linux/nl"
)

func neighBody(t testing.TB, fam uint8, link int32, state uint16, ip netip.Addr, mac []byte) []byte {
	h := make([]byte, ndmsgLen)
	h[0] = fam
	order.PutUint32(h[4:], uint32(link)) // #nosec G115 -- test value
	order.PutUint16(h[8:], state)
	b := nl.NewBuilder(order).Raw(h).Bytes(ndaDst, ip.AsSlice())
	if mac != nil {
		b = b.Bytes(ndaLL, mac)
	}
	out, err := b.Done()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// T-G2-01: an ndmsg with NDA_DST and NDA_LLADDR decodes; a missing NDA_DST, a short header and a
// wrong-sized address fail; incomplete and failed entries are not "seen".
func TestDecodeNeigh(t *testing.T) {
	mac := []byte{0x02, 0, 0x5e, 0, 0x53, 1}
	n, err := decodeNeigh(neighBody(t, afInet, 3, NudReachable, netip.MustParseAddr("192.0.2.7"), mac))
	if err != nil || n.Link != 3 || n.IP != netip.MustParseAddr("192.0.2.7") || !n.HasLL || n.MAC[5] != 1 || !n.Seen() {
		t.Fatalf("got %+v %v", n, err)
	}
	n, err = decodeNeigh(neighBody(t, afInet6, 3, NudFailed, netip.MustParseAddr("2001:db8::7"), nil))
	if err != nil || n.Seen() {
		t.Fatalf("failed entry: %+v %v", n, err)
	}
	if _, err := decodeNeigh(make([]byte, 5)); err == nil {
		t.Fatal("short ndmsg decoded")
	}
	if _, err := decodeNeigh(make([]byte, ndmsgLen)); err == nil {
		t.Fatal("ndmsg without NDA_DST decoded")
	}
	if _, err := decodeNeigh(neighBody(t, afInet6, 3, NudStale, netip.MustParseAddr("192.0.2.7"), mac)); err == nil {
		t.Fatal("4-byte address of family inet6 decoded")
	}
}

func FuzzRtnlNeigh(f *testing.F) {
	f.Add(neighBody(f, afInet, 2, NudStale, netip.MustParseAddr("192.0.2.9"), []byte{2, 0, 0, 0, 0, 9}))
	f.Fuzz(func(_ *testing.T, b []byte) { _, _ = decodeNeigh(b) })
}
