package firewall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/sockdiag"
	"nmb/platform/linux/tune"
)

func lanIP(n int) netip.Addr { return reserved.IPv4(reserved.BlockISP, n) }

const echoPort = 9000

// listenAt serves on addr in node n: SSH-like holders, or the echo of the peer's address.
func listenAt(t *testing.T, n *netns.Node, ap netip.AddrPort, echo bool) {
	t.Helper()
	var l net.Listener
	if err := n.Do(func() (err error) { l, err = net.Listen("tcp", ap.String()); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for c, err := l.Accept(); err == nil; c, err = l.Accept() {
			if echo {
				_, _ = io.WriteString(c, c.RemoteAddr().String())
				_ = c.Close()
				continue
			}
			go hold(c)
		}
	}()
}

// via dials the upstream from the LAN client and returns the source the upstream saw.
func via(n *netns.Node) (string, error) {
	var seen string
	err := n.Do(func() error {
		d := net.Dialer{Timeout: time.Second}
		c, err := d.Dial("tcp", netip.AddrPortFrom(wan(2), echoPort).String())
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		b, err := io.ReadAll(io.LimitReader(c, 64))
		seen = string(b)
		return err
	})
	return seen, err
}

// routerBed cables the box between a LAN client (cl) and an upstream host on the WAN (up).
func routerBed(b *netns.Bed) (box, cl, up *netns.Node) {
	box, cl, up = b.Node("box"), b.Node("cl"), b.Node("up")
	b.Cable(box, "lan0", cl, "c0")
	b.Cable(box, "wan0", up, "u0")
	b.Addr(box, "lan0", netip.PrefixFrom(lanIP(1), 24))
	b.Addr(cl, "c0", netip.PrefixFrom(lanIP(2), 24))
	b.Addr(box, "wan0", netip.PrefixFrom(wan(1), 24))
	b.Addr(up, "u0", netip.PrefixFrom(wan(2), 24))
	b.Route(cl, netip.MustParsePrefix("0.0.0.0/0"), lanIP(1))
	return box, cl, up
}

// ownerSession opens the owner's SSH session from the LAN client, the one the guard keeps.
func ownerSession(t *testing.T, cl *netns.Node) net.Conn {
	t.Helper()
	var held net.Conn
	if err := cl.Do(func() (err error) {
		held, err = net.Dial("tcp", netip.AddrPortFrom(lanIP(1), PortSSH).String())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return held
}

// fwdStep is step with ip_forward of the box's namespace as the forwarding target.
func fwdStep(n *netns.Node, ctx context.Context, c *Controller) error {
	if err := n.Do(func() error {
		f, err := nft.OpenForwarding(tune.ProcSys)
		c.Forward = f
		return err
	}); err != nil {
		return err
	}
	return step(n, ctx, c)
}

// T-NAT-1: router mode NATs the LAN to the WAN with the box's address, forwarding follows the
// verified tables, and leaving router mode takes NAT and forwarding away again.
func TestRouterInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := routerBed(b)
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		listenAt(t, box, netip.AddrPortFrom(wan(1), PortIperf3), false)
		listenAt(t, up, netip.AddrPortFrom(wan(2), echoPort), true)
		ctx := tier.RealDeadline(t, 30*time.Second)
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established}
		if err := routerCheck(ctx, box, cl, up, c); err != nil {
			t.Fatal(err)
		}
	})
}

func routerCheck(ctx context.Context, box, cl, up *netns.Node, c *Controller) error {
	if _, err := via(cl); err == nil {
		return errors.New("forwarded before router mode")
	}
	var held net.Conn
	if err := cl.Do(func() (err error) {
		held, err = net.Dial("tcp", netip.AddrPortFrom(lanIP(1), PortSSH).String())
		return err
	}); err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	if !c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"}) {
		return errors.New("router links refused")
	}
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateVerified || !st.Forwarding {
		return fmt.Errorf("router: %+v", st)
	}
	seen, err := via(cl)
	if ap, perr := netip.ParseAddrPort(seen); err != nil || perr != nil || ap.Addr() != wan(1) {
		return fmt.Errorf("NAT: seen %q, %v", seen, err)
	}
	if reach(up, PortIperf3) == nil {
		return errors.New("iPerf3 open from the WAN")
	}
	c.SetRouter(nil)
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateOff || st.Forwarding {
		return fmt.Errorf("after router: %+v", st)
	}
	if _, err := via(cl); err == nil {
		return errors.New("still forwarding after router mode")
	}
	return nil
}

// Port forwarding: a connection from the WAN to the box's forwarded port reaches the LAN host
// (the dnat in nmb_nat's prerouting and the forward chain's "ct status dnat"); another port
// stays closed; an empty list closes it again.
func TestPortForwardInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := routerBed(b)
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		listenAt(t, cl, netip.AddrPortFrom(lanIP(2), echoPort), true)
		ctx := tier.RealDeadline(t, 30*time.Second)
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established}
		if err := forwardCheck(ctx, box, cl, up, c); err != nil {
			t.Fatal(err)
		}
	})
}

// from dials the box's WAN address at port from the upstream and returns what the far end echoed.
func from(n *netns.Node, port uint16) (string, error) {
	var seen string
	err := n.Do(func() error {
		d := net.Dialer{Timeout: time.Second}
		c, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), port).String())
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		b, err := io.ReadAll(io.LimitReader(c, 64))
		seen = string(b)
		return err
	})
	return seen, err
}

func forwardCheck(ctx context.Context, box, cl, up *netns.Node, c *Controller) error {
	var held net.Conn
	if err := cl.Do(func() (err error) {
		held, err = net.Dial("tcp", netip.AddrPortFrom(lanIP(1), PortSSH).String())
		return err
	}); err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	lan := netip.PrefixFrom(lanIP(1), 24)
	c.LAN = func() netip.Prefix { return lan }
	c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
	if !c.SetForwards([]PortForward{{Proto: ProtoTCP, Port: 8022, To: lanIP(2), ToPort: echoPort}}) {
		return errors.New("forward refused")
	}
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.State != StateVerified || st.PortForwards != 1 {
		return fmt.Errorf("status %+v", st)
	}
	seen, err := from(up, 8022)
	if ap, perr := netip.ParseAddrPort(seen); err != nil || perr != nil || ap.Addr() != wan(2) {
		return fmt.Errorf("forward: seen %q, %v", seen, err)
	}
	if _, err := from(up, 8023); err == nil {
		return errors.New("8023 open")
	}
	if err := movedLAN(ctx, box, up, c, &lan); err != nil {
		return err
	}
	c.SetForwards(nil)
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if _, err := from(up, 8022); err == nil {
		return errors.New("8022 open after the list was emptied")
	}
	return nil
}

// movedLAN: the LAN plan changes (net.set) so the target is outside it. The next step, router
// mode entered again, and a restart that loads the kept list all leave the DNAT out.
func movedLAN(ctx context.Context, box, up *netns.Node, c *Controller, lan *netip.Prefix) error {
	old := *lan
	*lan = netip.PrefixFrom(wan(9), 24) // another block: the target is outside
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.PortForwards != 0 || len(st.ForwardsOff) != 1 || st.ForwardsOff[0].Reason != OffLAN {
		return fmt.Errorf("moved LAN: %+v", st)
	}
	if _, err := from(up, 8022); err == nil {
		return errors.New("off-LAN forward still open")
	}
	c.SetRouter(nil)
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if _, err := from(up, 8022); err == nil {
		return errors.New("off-LAN forward open after router mode again")
	}
	restarted := &Controller{Enforce: c.Enforce, Conns: c.Conns, LAN: c.LAN} // netd's restart with the kept file
	restarted.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
	if !restarted.SetForwards(c.Forwards()) {
		return errors.New("kept list refused")
	}
	if err := fwdStep(box, ctx, restarted); err != nil {
		return err
	}
	if _, err := from(up, 8022); err == nil || restarted.Status().PortForwards != 0 {
		return errors.New("off-LAN forward open after a restart")
	}
	*lan = old
	return fwdStep(box, ctx, c)
}
