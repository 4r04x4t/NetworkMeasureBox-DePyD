package dhcpd

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"

	"golang.org/x/sys/unix"
)

func lanAddr(n int) netip.Addr { return reserved.IPv4(reserved.BlockISP, n) }

// nsService is a service whose sockets are made in node n.
func nsService(n *netns.Node, link string, p Plan, probe bool) *Service {
	clk := nmbclock.New(nil, nil) // socket deadlines are wall times
	s := &Service{Link: link, MAC: own, Plan: p, Clock: clk}
	s.Listen = func() (c *net.UDPConn, err error) {
		err = n.Do(func() (e error) { c, e = Listen(link, 67); return e })
		return c, err
	}
	s.Probe = func(ctx context.Context) (ids []netip.Addr, err error) {
		if !probe {
			return nil, nil
		}
		err = n.Do(func() (e error) { ids, e = Probe(ctx, link, own, p.Addr.Addr(), clk); return e })
		return ids, err
	}
	return s
}

func nsPlan(self int) Plan {
	return Plan{Addr: netip.PrefixFrom(lanAddr(self), 24), Start: lanAddr(100), End: lanAddr(110), Lease: time.Hour}
}

// T-N05 (serve): on a real link a client without a lease gets an offer and an ACK by broadcast.
func TestServeInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl := b.Node("box"), b.Node("cl")
		b.Cable(box, "lan0", cl, "c0")
		b.Addr(box, "lan0", netip.PrefixFrom(lanAddr(1), 24))
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 30*time.Second))
		defer stop()
		s := nsService(box, "lan0", nsPlan(1), true)
		go s.Run(ctx)
		waitState(t, ctx, s, StateServing)
		if err := dora(cl); err != nil {
			t.Fatal(err, s.Status())
		}
		if s.Status().Leases != 1 {
			t.Fatalf("status %+v", s.Status())
		}
	})
}

// N-05 Q1: another server on the link before the box serves: the box does not serve.
func TestForeignServerInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, rogue := b.Node("box"), b.Node("rogue")
		b.Cable(box, "lan0", rogue, "r0")
		b.Addr(box, "lan0", netip.PrefixFrom(lanAddr(1), 24))
		b.Addr(rogue, "r0", netip.PrefixFrom(lanAddr(2), 24))
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 40*time.Second))
		defer stop()
		r := nsService(rogue, "r0", nsPlan(2), false)
		r.MAC = macB
		go r.Run(ctx)
		waitState(t, ctx, r, StateServing)
		s := nsService(box, "lan0", nsPlan(1), true)
		go s.Run(ctx)
		waitState(t, ctx, s, StateForeign)
		if f := s.Status().Foreign; len(f) != 1 || f[0] != lanAddr(2).String() {
			t.Fatalf("status %+v", s.Status())
		}
	})
}

func waitState(t *testing.T, ctx context.Context, s *Service, want string) {
	t.Helper()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for s.Status().State != want {
		select {
		case <-ctx.Done():
			t.Fatalf("state %q, want %q", s.Status().State, want)
		case <-tick.C:
		}
	}
}

// dora runs DISCOVER, REQUEST from the client node and checks the ACK.
func dora(cl *netns.Node) error {
	var c *client
	if err := cl.Do(func() (e error) { c, e = newClient("c0"); return e }); err != nil {
		return err
	}
	defer func() { _ = unix.Close(c.fd) }()
	off, err := exchange(c, request(Discover, macA, nil))
	if err != nil || off.Type != Offer {
		return errorf("offer", off, err)
	}
	ack, err := exchange(c, request(Request, macA, func(m *Msg) { m.ReqIP, m.ServerID = off.YIAddr, lanAddr(1) }))
	if err != nil || ack.Type != Ack || ack.YIAddr != off.YIAddr {
		return errorf("ack", ack, err)
	}
	return nil
}
