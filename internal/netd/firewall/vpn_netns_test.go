//go:build !router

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
	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/wgnl"
)

// wgEnd makes a WireGuard link in node n: its key, its address, one peer, a route.
type wgEnd struct {
	name, alias string
	key, peer   wgkey.Key
	port        uint16
	addr        netip.Prefix
	allowed     netip.Prefix
	endpoint    netip.AddrPort
	route       netip.Prefix
}

func (e wgEnd) make(n *netns.Node) error {
	return n.Do(func() error {
		ctx := context.Background()
		rt, err := rtnl.Open()
		if err != nil {
			return err
		}
		defer func() { _ = rt.Close() }()
		wg, err := wgnl.Open(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = wg.Close() }()
		if err := rt.LinkCreate(ctx, "wireguard", e.name, e.alias); err != nil {
			return err
		}
		l, err := rt.LinkByName(ctx, e.name)
		if err != nil {
			return err
		}
		cfg := wgnl.Config{PrivateKey: &e.key, Peers: []wgnl.PeerConfig{{PublicKey: e.peer, Endpoint: e.endpoint, AllowedIPs: []netip.Prefix{e.allowed}}}}
		if e.port != 0 {
			cfg.ListenPort = &e.port
		}
		if err := wg.Configure(ctx, l.Index, cfg); err != nil {
			return err
		}
		if err := rt.AddrAdd(ctx, l.Index, e.addr); err != nil {
			return err
		}
		if err := rt.LinkSetUp(ctx, l.Index, true); err != nil {
			return err
		}
		if e.route.IsValid() {
			return rt.RouteAdd(ctx, rtnl.Route{Dst: e.route, Link: l.Index})
		}
		return nil
	})
}

// T-NS-TUNNEL, forwarding part (brief N-13 4.9): a phone on the VPN reaches a host behind the
// box's uplink, seen with the box's uplink address (masquerade); before nmb_vpn and after the
// VPN's inputs are cleared it reaches nothing, and forwarding is off again.
func TestVPNForwardingInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		b.NeedKind("wireguard")
		box, ph, up := b.Node("box"), b.Node("phone"), b.Node("up")
		b.Cable(box, "lan0", ph, "p0")
		b.Cable(box, "up0", up, "u0")
		b.Addr(box, "lan0", netip.PrefixFrom(lanIP(1), 24))
		b.Addr(ph, "p0", netip.PrefixFrom(lanIP(2), 24))
		b.Addr(box, "up0", netip.PrefixFrom(wan(1), 24))
		b.Addr(up, "u0", netip.PrefixFrom(wan(2), 24))
		far := reserved.IPv4(reserved.BlockInternet, 7)
		b.Addr(up, "u0", netip.PrefixFrom(far, 32))
		b.Route(box, netip.MustParsePrefix("0.0.0.0/0"), wan(2))
		listenAt(t, up, netip.AddrPortFrom(far, echoPort), true)
		boxKey, phKey := wgkey.Generate(), wgkey.Generate()
		srv := netip.PrefixFrom(tun4.Addr().Next(), 24)
		phAddr := srv.Addr().Next()
		if err := (wgEnd{name: VPNLink, alias: VPNAlias, key: boxKey, peer: phKey.Public(), port: 51820, addr: srv,
			allowed: netip.PrefixFrom(phAddr, 32)}).make(box); err != nil {
			t.Fatal(err)
		}
		if err := (wgEnd{name: "wgph", alias: "nmb:test-phone", key: phKey, peer: boxKey.Public(), addr: netip.PrefixFrom(phAddr, 32),
			allowed: netip.MustParsePrefix("0.0.0.0/0"), endpoint: netip.AddrPortFrom(lanIP(1), 51820), route: netip.PrefixFrom(far, 32)}).make(ph); err != nil {
			t.Fatal(err)
		}
		ctx := tier.RealDeadline(t, 30*time.Second)
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }}
		if err := vpnCheck(ctx, box, ph, c, far); err != nil {
			t.Fatal(err)
		}
	})
}

// dialFar dials the far host from the phone and returns the source it saw.
func dialFar(n *netns.Node, far netip.Addr) (string, error) {
	var seen string
	err := n.Do(func() error {
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.Dial("tcp", netip.AddrPortFrom(far, echoPort).String())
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

func vpnCheck(ctx context.Context, box, ph *netns.Node, c *Controller, far netip.Addr) error {
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if _, err := dialFar(ph, far); err == nil {
		return errors.New("forwarded before the VPN's inputs")
	}
	c.SetVPN(&VPN{Port: 51820, Subnet4: tun4})
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.VPN == nil || st.VPN.State != VPNActive || !st.Forwarding {
		return fmt.Errorf("vpn: %+v %+v", st, st.VPN)
	}
	seen, err := dialFar(ph, far)
	if ap, perr := netip.ParseAddrPort(seen); err != nil || perr != nil || ap.Addr() != wan(1) {
		return fmt.Errorf("masquerade: seen %q, %v", seen, err)
	}
	c.SetVPN(nil)
	if err := fwdStep(box, ctx, c); err != nil {
		return err
	}
	if st := c.Status(); st.Forwarding || st.VPN != nil {
		return fmt.Errorf("after clear: %+v", st)
	}
	if _, err := dialFar(ph, far); err == nil {
		return errors.New("still forwarding after the VPN's inputs were cleared")
	}
	return nil
}
