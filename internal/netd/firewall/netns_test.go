package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

func wan(n int) netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, n) }

func serve(t *testing.T, n *netns.Node, ports ...uint16) {
	t.Helper()
	for _, p := range ports {
		var l net.Listener
		if err := n.Do(func() (err error) { l, err = net.Listen("tcp", netip.AddrPortFrom(wan(1), p).String()); return err }); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go acceptAll(l)
	}
}

// acceptAll holds each connection until the peer closes it.
func acceptAll(l net.Listener) {
	for c, err := l.Accept(); err == nil; c, err = l.Accept() {
		go hold(c)
	}
}

func hold(c net.Conn) {
	b := make([]byte, 1)
	_, _ = c.Read(b)
	_ = c.Close()
}

func reach(n *netns.Node, port uint16) error {
	return n.Do(func() error {
		d := net.Dialer{Timeout: time.Second}
		c, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), port).String())
		if err == nil {
			_ = c.Close()
		}
		return err
	})
}

// step runs one controller step inside the box's namespace with a fresh snapshot.
func step(n *netns.Node, ctx context.Context, c *Controller) error {
	return n.Do(func() error {
		be, err := rtnl.Open()
		if err != nil {
			return err
		}
		defer func() { _ = be.Close() }()
		s, err := be.Snapshot(ctx)
		if err != nil {
			return err
		}
		fw, err := nft.Open()
		if err != nil {
			return err
		}
		defer func() { _ = fw.Close() }()
		c.Backend = fw
		c.Step(ctx, s)
		return nil
	})
}

// T-WAN-1 (standalone part), never locking the owner out: without an owner session nothing is
// applied; with one, its link keeps SSH and the web port while iPerf3 closes; off opens again.
func TestEnforceInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		b.Addr(a, "v0", netip.PrefixFrom(wan(1), 24))
		b.Addr(z, "v1", netip.PrefixFrom(wan(2), 24))
		serve(t, a, PortSSH, PortWeb, PortIperf3)
		ctx := tier.RealDeadline(t, 30*time.Second)
		on := true
		c := &Controller{Enforce: func() (bool, string) { return on, "" }, Conns: sockdiag.Established}
		if err := check(ctx, a, z, c, &on); err != nil {
			t.Fatal(err)
		}
	})
}

func check(ctx context.Context, a, z *netns.Node, c *Controller, on *bool) error {
	if err := step(a, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateRefused || reach(z, PortIperf3) != nil {
		return fmt.Errorf("without a session: %+v", st)
	}
	var held net.Conn
	if err := z.Do(func() (err error) {
		held, err = net.Dial("tcp", netip.AddrPortFrom(wan(1), PortSSH).String())
		return err
	}); err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	if err := step(a, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateVerified || len(st.OwnerLinks) != 1 || st.OwnerLinks[0] != "v0" {
		return fmt.Errorf("with a session: %+v", st)
	}
	if reach(z, PortWeb) != nil || reach(z, PortSSH) != nil {
		return errors.New("the owner's ports closed")
	}
	if reach(z, PortIperf3) == nil {
		return errors.New("iPerf3 open from an untrusted uplink")
	}
	*on = false
	if err := step(a, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateOff || reach(z, PortIperf3) != nil {
		return fmt.Errorf("off: %+v", st)
	}
	return nil
}
