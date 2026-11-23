package sock

import (
	"errors"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/echo"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// T-M01-02 (REQ-RM-0017, REQ-PP-0032, REQ-AR-0008), T-M01-31 (netns part): in a node whose
// ping_group_range holds the test's group, the datagram ICMP socket opens without any
// capability of the host, takes the new receive timestamp, reports its receive buffer, and an
// echo request to the node's own loopback address comes back as a reply with the same sequence
// and token, from that address, with a kernel timestamp. A send to an address without a route
// is refused with ENETUNREACH (the engine's "lost, unsendable").
func TestEchoSocketInNode(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		clk := fakeclock.New(time.Date(2025, 11, 11, 12, 0, 0, 0, time.UTC), time.UTC)
		var s *Socket
		if err := b.Main().Do(func() (err error) { s, err = Open(echo.V4, 64<<10, 8, clk); return err }); err != nil {
			t.Fatalf("open: %v", err)
		}
		defer func() { _ = s.Close() }()
		if s.Stamps() != StampsNew || s.RcvBuf() <= 0 {
			t.Fatalf("stamps %s, rcvbuf %d", s.Stamps().Code(), s.RcvBuf())
		}
		tok := echo.Token{Nonce: 0x0102030405060708, Gen: 1, Counter: 9}
		msg, _ := echo.Build(make([]byte, echo.MsgLen), echo.V4, 77, tok, 0)
		lo := netip.MustParseAddr("127.0.0.1")
		if err := s.Send(msg, lo); err != nil {
			t.Fatalf("send: %v", err)
		}
		waitReply(t, s, tok, lo)
		if err := s.Send(msg, netip.MustParseAddr("203.0.113.1")); !errors.Is(err, syscall.ENETUNREACH) {
			t.Fatalf("send without a route: %v, want ENETUNREACH", err)
		}
		if err := s.Send(msg, netip.MustParseAddr("2001:db8::1")); !errors.Is(err, syscall.EAFNOSUPPORT) {
			t.Fatalf("an IPv6 address on the IPv4 socket: %v", err)
		}
	})
}

// T-M01-02, T-M01-23 (O-F04-378): with the range off (a fresh namespace's value) the socket is
// refused with ErrNotPermitted, so the engine reports icmp_not_permitted and takes no sample.
func TestEchoSocketRefusedOutsideGroupRange(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		clk := fakeclock.New(time.Date(2025, 11, 11, 12, 0, 0, 0, time.UTC), time.UTC)
		err := b.Main().Do(func() error {
			s, err := Open(echo.V4, 0, 8, clk)
			if err == nil {
				_ = s.Close()
			}
			return err
		})
		if !errors.Is(err, ErrNotPermitted) {
			t.Fatalf("open: %v, want ErrNotPermitted", err)
		}
	}, netns.NoUnprivICMP())
}

// waitReply takes the next packet of s and checks that it is the reply to sequence 77 with tok
// from from, with a kernel timestamp.
func waitReply(t *testing.T, s *Socket, tok echo.Token, from netip.Addr) {
	t.Helper()
	ctx := tier.RealDeadline(t, 10*time.Second)
	select {
	case p := <-s.Packets():
		r, err := echo.Parse(p.Head[:min(p.N, HeadLen)], echo.V4)
		if err != nil || r.Seq != 77 || r.Token != tok || p.From != from || !p.KernelOK || p.Trunc || p.N != echo.MsgLen {
			t.Fatalf("reply %+v (%v), packet %+v", r, err, p)
		}
	case <-ctx.Done():
		t.Fatal("no reply from the node's loopback address")
	}
}
