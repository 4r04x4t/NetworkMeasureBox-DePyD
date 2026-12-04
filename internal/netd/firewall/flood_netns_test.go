package firewall

import (
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/flood"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/sockdiag"
)

// SEC-FLOOD T-FLOOD-1: router mode under a SYN flood and an ICMP echo flood from the WAN: the
// LAN client still reaches the box and the internet, the counters rise, the alert rises, and
// the WAN's own service still answers a normal client afterwards.
func TestRouterFloodInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := b.Node("box"), b.Node("cl"), b.Node("up")
		b.Cable(box, "lan0", cl, "c0")
		b.Cable(box, "wan0", up, "u0")
		b.Addr(box, "lan0", netip.PrefixFrom(lanIP(1), 24))
		b.Addr(cl, "c0", netip.PrefixFrom(lanIP(2), 24))
		b.Addr(box, "wan0", netip.PrefixFrom(wan(1), 24))
		b.Addr(up, "u0", netip.PrefixFrom(wan(2), 24))
		b.Route(cl, netip.MustParsePrefix("0.0.0.0/0"), lanIP(1))
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		listenAt(t, box, netip.AddrPortFrom(wan(1), PortIperf3), false)
		listenAt(t, up, netip.AddrPortFrom(wan(2), echoPort), true)
		ctx := tier.RealDeadline(t, 60*time.Second)
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established, Clock: clock.New(nil, nil)}
		var held net.Conn
		if err := cl.Do(func() (err error) {
			held, err = net.Dial("tcp", netip.AddrPortFrom(lanIP(1), PortSSH).String())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Close() }()
		c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
		if err := fwdStep(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if st := c.Status(); st.Flood == nil || st.Flood.State != FloodActive || st.Flood.Mode != "router" {
			t.Fatalf("flood table: %+v", st.Flood)
		}
		time.Sleep(time.Second)
		if err := up.Do(func() error {
			for _, port := range []uint16{PortIperf3, 4444} {
				if n, err := flood.SYN(wan(2), netip.AddrPortFrom(wan(1), port), 5000); err != nil || n == 0 {
					return fmt.Errorf("syn flood: %d %v", n, err)
				}
			}
			if n, err := flood.Echo(wan(1), 2000); err != nil || n == 0 {
				return fmt.Errorf("echo flood: %d %v", n, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if seen, err := via(cl); err != nil || seen == "" { // the LAN keeps working
			t.Errorf("LAN to the internet during the flood: %q %v", seen, err)
		}
		if err := step(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		f := c.Status().Flood
		if f == nil || f.Counters[CountSynSrc] < 5000 || f.Counters[CountEcho] < 1000 || !f.Alert || f.Alerts != 1 {
			t.Fatalf("after the flood: %+v", f)
		}
		time.Sleep(2 * time.Second) // the source's bucket refills
		if err := up.Do(func() error {
			d := net.Dialer{Timeout: time.Second}
			cn, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), PortIperf3).String())
			if err == nil {
				_ = cn.Close()
			}
			return err
		}); err == nil {
			t.Error("iperf3 open on the WAN in router mode") // still closed: the flood table opens nothing
		}
	})
}

// SEC-FLOOD2 T-FLOOD-2: a forwarded port's open connections per source are capped at
// forward_conns_per_source (connlimit in the forward hook); the connections under the cap work
// and the drops are counted as forward_conns.
func TestForwardConnLimitInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := b.Node("box"), b.Node("cl"), b.Node("up")
		b.Cable(box, "lan0", cl, "c0")
		b.Cable(box, "wan0", up, "u0")
		b.Addr(box, "lan0", netip.PrefixFrom(lanIP(1), 24))
		b.Addr(cl, "c0", netip.PrefixFrom(lanIP(2), 24))
		b.Addr(box, "wan0", netip.PrefixFrom(wan(1), 24))
		b.Addr(up, "u0", netip.PrefixFrom(wan(2), 24))
		b.Route(cl, netip.MustParsePrefix("0.0.0.0/0"), lanIP(1))
		const svc = 9443
		listenAt(t, cl, netip.AddrPortFrom(lanIP(2), svc), false) // holds every connection open
		ctx := tier.RealDeadline(t, 60*time.Second)
		const limit = 10
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established, Clock: clock.New(nil, nil),
			Flood: func() FloodConfig { f := DefaultFlood(); f.ConnsPerSource = limit; return f }}
		lan := netip.PrefixFrom(lanIP(1), 24)
		c.LAN = func() netip.Prefix { return lan }
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		var guard net.Conn // the owner's session the guard keeps
		if err := cl.Do(func() (err error) {
			guard, err = net.Dial("tcp", netip.AddrPortFrom(lanIP(1), PortSSH).String())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = guard.Close() }()
		c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
		if !c.SetForwards([]PortForward{{Proto: ProtoTCP, Port: 8443, To: lanIP(2), ToPort: svc}}) {
			t.Fatal("forward not taken")
		}
		if err := fwdStep(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if st := c.Status(); st.State != StateVerified || st.PortForwards != 1 {
			t.Fatalf("status %+v", st)
		}
		var held []net.Conn
		defer func() {
			for _, h := range held {
				_ = h.Close()
			}
		}()
		failed := 0
		_ = up.Do(func() error {
			d := net.Dialer{Timeout: 700 * time.Millisecond}
			for range limit + 5 {
				cn, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), 8443).String())
				if err != nil {
					failed++
					continue
				}
				held = append(held, cn)
			}
			return nil
		})
		if len(held) != limit || failed != 5 {
			t.Fatalf("%d connections open, %d refused; want %d and 5", len(held), failed, limit)
		}
		if err := step(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if f := c.Status().Flood; f == nil || f.Counters[CountFwdConn] < 5 {
			t.Fatalf("forward_conns not counted: %+v", f)
		}
		_ = held[0].Close() // one closes: one more fits
		held = held[1:]
		time.Sleep(300 * time.Millisecond)
		if err := up.Do(func() error {
			d := net.Dialer{Timeout: time.Second}
			cn, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), 8443).String())
			if err == nil {
				held = append(held, cn)
			}
			return err
		}); err != nil {
			t.Errorf("a connection under the cap again: %v", err)
		}
	})
}
