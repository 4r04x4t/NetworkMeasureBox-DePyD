package netx

import (
	"context"
	"crypto/rand"
	"net"
	"net/netip"
	"testing"
	"time"
)

// TestLookupDirect asks a name server on loopback that first sends a reply with a wrong id
// (ignored), then the answer.
func TestLookupDirect(t *testing.T) {
	pc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = pc.Close() }()
	go func() {
		buf := make([]byte, 512)
		n, from, err := pc.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		q := buf[:n]
		bad := dnsReply(q, 0, rec(TypeA, []byte{10, 0, 0, 1}))
		bad[0] ^= 0xff
		_, _ = pc.WriteToUDPAddrPort(bad, from)
		_, _ = pc.WriteToUDPAddrPort(dnsReply(q, 0, rec(TypeA, []byte{192, 0, 2, 9})), from)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := LookupDirect(ctx, []netip.AddrPort{pc.LocalAddr().(*net.UDPAddr).AddrPort()}, "lon.example", func(b []byte) error {
		_, err := rand.Read(b)
		return err
	})
	if err != nil || len(got) != 1 || got[0] != netip.MustParseAddr("192.0.2.9") {
		t.Fatalf("got %v %v", got, err)
	}
	lit, err := LookupDirect(ctx, nil, "2001:db8::5", nil)
	if err != nil || lit[0] != netip.MustParseAddr("2001:db8::5") {
		t.Fatalf("literal %v %v", lit, err)
	}
}
