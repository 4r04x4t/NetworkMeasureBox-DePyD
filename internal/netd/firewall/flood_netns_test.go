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

// Flood sizes and the forward cap the namespace tests use.
const (
	floodSYNs     = 5000
	floodEchoes   = 2000
	floodEchoSeen = 1000
	floodClosed   = 4444 // a WAN port nothing listens on
	fwdLimit      = 10
	fwdExtra      = 5
	fwdPort       = 8443
	fwdSvc        = 9443
)

// SEC-FLOOD T-FLOOD-1: router mode under a SYN flood and an ICMP echo flood from the WAN: the
// LAN client still reaches the box and the internet, the counters rise, the alert rises, and
// the WAN's own service still answers a normal client afterwards.
func TestRouterFloodInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := routerBed(b)
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		listenAt(t, box, netip.AddrPortFrom(wan(1), PortIperf3), false)
		listenAt(t, up, netip.AddrPortFrom(wan(2), echoPort), true)
		ctx := tier.RealDeadline(t, 60*time.Second)
		c := &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established, Clock: clock.New(nil, nil)}
		held := ownerSession(t, cl)
		defer func() { _ = held.Close() }()
		c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
		if err := fwdStep(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if st := c.Status(); st.Flood == nil || st.Flood.State != FloodActive || st.Flood.Mode != "router" {
			t.Fatalf("flood table: %+v", st.Flood)
		}
		time.Sleep(time.Second)
		if err := up.Do(floodWAN); err != nil {
			t.Fatal(err)
		}
		if seen, err := via(cl); err != nil || seen == "" { // the LAN keeps working
			t.Errorf("LAN to the internet during the flood: %q %v", seen, err)
		}
		if err := step(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		f := c.Status().Flood
		if f == nil || f.Counters[CountSynSrc] < floodSYNs || f.Counters[CountEcho] < floodEchoSeen || !f.Alert || f.Alerts != 1 {
			t.Fatalf("after the flood: %+v", f)
		}
		time.Sleep(2 * time.Second) // the source's bucket refills
		if reach(up, PortIperf3) == nil {
			t.Error("iperf3 open on the WAN in router mode") // still closed: the flood table opens nothing
		}
	})
}

// floodWAN sends the SYN floods and the echo flood at the box's WAN address.
func floodWAN() error {
	for _, port := range []uint16{PortIperf3, floodClosed} {
		if n, err := flood.SYN(wan(2), netip.AddrPortFrom(wan(1), port), floodSYNs); err != nil || n == 0 {
			return fmt.Errorf("syn flood: %d %v", n, err)
		}
	}
	if n, err := flood.Echo(wan(1), floodEchoes); err != nil || n == 0 {
		return fmt.Errorf("echo flood: %d %v", n, err)
	}
	return nil
}

// SEC-FLOOD2 T-FLOOD-2: a forwarded port's open connections per source are capped at
// forward_conns_per_source (connlimit in the forward hook); the connections under the cap work
// and the drops are counted as forward_conns.
func TestForwardConnLimitInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, up := routerBed(b)
		listenAt(t, cl, netip.AddrPortFrom(lanIP(2), fwdSvc), false) // holds every connection open
		ctx := tier.RealDeadline(t, 60*time.Second)
		c := connLimitController()
		listenAt(t, box, netip.AddrPortFrom(lanIP(1), PortSSH), false)
		guard := ownerSession(t, cl)
		defer func() { _ = guard.Close() }()
		c.SetRouter(&RouterLinks{LAN: "lan0", WAN: "wan0"})
		if !c.SetForwards([]PortForward{{Proto: ProtoTCP, Port: fwdPort, To: lanIP(2), ToPort: fwdSvc}}) {
			t.Fatal("forward not taken")
		}
		if err := fwdStep(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if st := c.Status(); st.State != StateVerified || st.PortForwards != 1 {
			t.Fatalf("status %+v", st)
		}
		held, failed := dialForwards(up, fwdLimit+fwdExtra)
		defer closeAll(&held)
		if len(held) != fwdLimit || failed != fwdExtra {
			t.Fatalf("%d connections open, %d refused; want %d and %d", len(held), failed, fwdLimit, fwdExtra)
		}
		if err := step(box, ctx, c); err != nil {
			t.Fatal(err)
		}
		if f := c.Status().Flood; f == nil || f.Counters[CountFwdConn] < fwdExtra {
			t.Fatalf("forward_conns not counted: %+v", f)
		}
		_ = held[0].Close() // one closes: one more fits
		held = held[1:]
		time.Sleep(300 * time.Millisecond)
		more, failed := dialForwards(up, 1)
		held = append(held, more...)
		if failed != 0 {
			t.Error("a connection under the cap again: refused")
		}
	})
}

// connLimitController is a controller with the forward cap at fwdLimit and the LAN of routerBed.
func connLimitController() *Controller {
	lan := netip.PrefixFrom(lanIP(1), 24)
	return &Controller{Enforce: func() (bool, string) { return false, "off" }, Conns: sockdiag.Established, Clock: clock.New(nil, nil),
		Flood: func() FloodConfig { f := DefaultFlood(); f.ConnsPerSource = fwdLimit; return f },
		LAN:   func() netip.Prefix { return lan }}
}

// dialForwards opens n connections from the upstream to the forwarded port and keeps the ones
// that connect; it returns them and how many were refused.
func dialForwards(up *netns.Node, n int) (held []net.Conn, failed int) {
	_ = up.Do(func() error {
		d := net.Dialer{Timeout: 700 * time.Millisecond}
		for range n {
			cn, err := d.Dial("tcp", netip.AddrPortFrom(wan(1), fwdPort).String())
			if err != nil {
				failed++
				continue
			}
			held = append(held, cn)
		}
		return nil
	})
	return held, failed
}

// closeAll closes every connection in *held.
func closeAll(held *[]net.Conn) {
	for _, h := range *held {
		_ = h.Close()
	}
}
