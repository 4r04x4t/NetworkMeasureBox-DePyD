package netns_test

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// hangLimit fails a test whose real traffic never arrives; it never decides a result (5.8).
const hangLimit = 20 * time.Second

func wan(n int) netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, n) }

func wan24(n int) netip.Prefix { return netip.PrefixFrom(wan(n), 24) }

// pair is two nodes a and z joined by one cable with 192.0.2.1/24 and 192.0.2.2/24.
func pair(b *netns.Bed) (*netns.Node, *netns.Node, *netns.Cable) {
	a, z := b.Node("a"), b.Node("z")
	c := b.Cable(a, "v0", z, "v1")
	b.Addr(a, "v0", wan24(1))
	b.Addr(z, "v1", wan24(2))
	return a, z, c
}

// REQ-RM-1353, REQ-TS-0199: an echo request crosses the cable and the far node's kernel answers.
func TestCableCarriesPing(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, _, c := pair(b)
		w := b.Watch(c)
		got, err := a.Ping(tier.RealDeadline(t, hangLimit), wan(2), 3)
		if err != nil || got != 3 {
			t.Fatalf("3 echo requests: %d replies, %v", got, err)
		}
		netns.AssertTrafficOn(t, w, c, 3*(14+20+8))
	})
}

// REQ-RM-1102, 5.4.6: the bed uses reserved values only. A cable's two ends get MAC addresses of
// the reserved 02:00:00 block, different from each other; Addr refuses an address that is not
// reserved, and loopback; Route refuses a destination or a gateway that is not reserved.
func TestBedTakesReservedValuesOnly(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z, _ := pair(b)
		ma, mz := a.Link("v0").MAC.String(), z.Link("v1").MAC.String()
		if !reserved.IsReservedMAC(ma) || !reserved.IsReservedMAC(mz) || ma == mz {
			t.Errorf("cable ends have the MAC addresses %s and %s, want two different ones of 02:00:00", ma, mz)
		}
		routes := len(a.Routes(unix.AF_INET))
		private := netip.AddrFrom4([4]byte{10, 1, 2, 3})
		loop := netip.AddrFrom4([4]byte{127, 0, 0, 2})
		for _, c := range []struct {
			name string
			call func(v *netns.Bed)
		}{
			{"Addr of a private address", func(v *netns.Bed) { v.Addr(a, "v0", netip.PrefixFrom(private, 8)) }},
			{"Addr of loopback", func(v *netns.Bed) { v.Addr(a, "v0", netip.PrefixFrom(loop, 8)) }},
			{"Route to a private network", func(v *netns.Bed) { v.Route(a, netip.PrefixFrom(private, 8), wan(2)) }},
			{"default Route via a private gateway", func(v *netns.Bed) { v.Route(a, netip.MustParsePrefix("0.0.0.0/0"), private) }},
		} {
			rec := host.NewRecorder(t)
			view := b.WithModules(rec, "", "")
			rec.Run(func(testing.TB) { c.call(view) })
			if !rec.Failed() || !containsLog(rec.Errors(), "reserved test address") {
				t.Errorf("%s: failed %v, errors %q", c.name, rec.Failed(), rec.Errors())
			}
		}
		if r := a.Routes(unix.AF_INET); len(r) != routes {
			t.Errorf("routes of a after the refusals: %+v, want the %d it had", r, routes)
		}
	})
}

// 5.4.2: a node, and the bed's own namespace, allow datagram ICMP for the bed's gids (a fresh
// namespace has the range off: TestNoUnprivICMPKeepsItOff shows the same socket refused).
func TestNodeAllowsDatagramICMP(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		for _, n := range []*netns.Node{b.Node("n"), b.Main()} {
			pc, err := n.OpenPing()
			if err != nil {
				t.Fatalf("datagram ICMP in %s: %v", n.Name(), err)
			}
			_ = pc.Close()
		}
	})
}

// NoUnprivICMP keeps the range off in every node, as a fresh namespace has it: the socket fails
// with EACCES.
func TestNoUnprivICMPKeepsItOff(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if _, err := b.Node("n").OpenPing(); !errors.Is(err, syscall.EACCES) {
			t.Fatalf("got %v, want EACCES", err)
		}
	}, netns.NoUnprivICMP())
}

// 5.4.2: pulling a cable takes the carrier from the other end; plugging gives it back.
func TestPullShowsNoCarrier(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, _, c := pair(b)
		carrier := func() bool {
			l := a.Link("v0")
			if !l.HasCarrier {
				t.Fatal("no IFLA_CARRIER")
			}
			return l.Carrier
		}
		if !carrier() {
			t.Fatal("no carrier on a new cable")
		}
		b.Pull(c)
		if carrier() {
			t.Fatal("carrier after the cable was pulled")
		}
		b.Plug(c)
		if !carrier() {
			t.Fatal("no carrier after the cable was plugged")
		}
	})
}

// 5.4.2: a bridge forwards between its ports: two clients on either side reach each other, and
// both cables count the traffic.
func TestBridgeForwards(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		sw, c1, c2 := b.Node("sw"), b.Node("c1"), b.Node("c2")
		k1 := b.Cable(c1, "eth0", sw, "p1")
		k2 := b.Cable(c2, "eth0", sw, "p2")
		b.Bridge(sw, "br0", "p1", "p2")
		b.Addr(c1, "eth0", wan24(11))
		b.Addr(c2, "eth0", wan24(12))
		w := b.Watch(k1, k2)
		if got, err := c1.Ping(tier.RealDeadline(t, hangLimit), wan(12), 2); err != nil || got != 2 {
			t.Fatalf("across the bridge: %d replies, %v", got, err)
		}
		netns.AssertTrafficOn(t, w, k1, 2*42)
		netns.AssertTrafficOn(t, w, k2, 2*42)
		if l := sw.Link("p1"); int64(l.Master) != int64(sw.Link("br0").Index) {
			t.Errorf("p1 master %d", l.Master)
		}
		if br := sw.Link("br0"); br.Kind != "bridge" || br.Info.VlanFiltering {
			t.Errorf("br0: kind %q, VLAN filtering %v; want a bridge without it", br.Kind, br.Info.VlanFiltering)
		}
	})
}

// REQ-TS-0177: the counters count the bytes of every frame: n datagrams of p bytes are at least
// n*(p+42) bytes (Ethernet 14, IPv4 20, UDP 8), and what one end sent the other received.
func TestCountersCountBytes(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z, _ := pair(b)
		before := [2]nl.Stats{b.Counters(a, "v0"), b.Counters(z, "v1")}
		const n, p = 10, 300
		sendUDP(t, a, wan(1), netip.AddrPortFrom(wan(2), 9), n, p)
		ta, rz := b.Counters(a, "v0").TxBytes-before[0].TxBytes, b.Counters(z, "v1").RxBytes-before[1].RxBytes
		if rz < n*(p+42) || ta != rz {
			t.Fatalf("a sent %d bytes, z received %d; want equal and at least %d", ta, rz, n*(p+42))
		}
	})
}

// sendUDP sends n datagrams of size bytes from an unconnected socket of the node, so the far
// side's "port unreachable" answers do not end the sending.
func sendUDP(t *testing.T, from *netns.Node, src netip.Addr, to netip.AddrPort, n, size int) {
	t.Helper()
	var conn net.PacketConn
	if !src.IsValid() {
		src = netip.IPv4Unspecified() // any address of the node; the routes choose
	}
	at := netip.AddrPortFrom(src, 0).String()
	if err := from.Do(func() (err error) { conn, err = net.ListenPacket("udp4", at); return err }); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	payload := make([]byte, size)
	for i := range n {
		if _, err := conn.WriteTo(payload, net.UDPAddrFromAddrPort(to)); err != nil {
			t.Fatalf("datagram %d: %v", i, err)
		}
	}
}

// 5.4.2: netem delays a link's outgoing traffic; the kernel's own TCP round-trip measure
// (TCP_INFO, on its monotonic clock) is at least the delay over the impaired cable and below it
// over a plain one.
func TestImpairDelay(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		const delay = 150 * time.Millisecond
		a, z, _ := pair(b)
		b.Impair(z, "v1", nl.Netem{Delay: delay})
		if rtt := tcpRTT(t, a, z, netip.AddrPortFrom(wan(2), 7001)); rtt < delay {
			t.Errorf("RTT over the impaired cable %v, want at least %v", rtt, delay)
		}
		k, m := b.Node("k"), b.Node("m")
		b.Cable(k, "v0", m, "v1")
		b.Addr(k, "v0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 1), 24))
		b.Addr(m, "v1", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
		if rtt := tcpRTT(t, k, m, netip.AddrPortFrom(reserved.IPv4(reserved.BlockISP, 2), 7001)); rtt >= delay {
			t.Errorf("RTT over a plain cable %v, want below %v", rtt, delay)
		}
	})
}

// tcpRTT connects from client to a server in srv, exchanges a few messages and returns the
// kernel's smoothed round-trip time of the connection.
func tcpRTT(t *testing.T, client, srv *netns.Node, at netip.AddrPort) time.Duration {
	t.Helper()
	var l net.Listener
	if err := srv.Do(func() (err error) { l, err = net.Listen("tcp", at.String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go echoOnce(l)
	var conn net.Conn
	if err := client.Do(func() (err error) { conn, err = net.Dial("tcp", at.String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	buf := make([]byte, 4)
	for range 3 {
		if _, err := conn.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(conn, buf); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := conn.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var info *unix.TCPInfo
	var ierr error
	if err := raw.Control(func(fd uintptr) { info, ierr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO) }); err != nil || ierr != nil {
		t.Fatalf("TCP_INFO: %v %v", err, ierr)
	}
	return time.Duration(info.Rtt) * time.Microsecond
}

func echoOnce(l net.Listener) {
	c, err := l.Accept()
	if err != nil {
		return
	}
	defer func() { _ = c.Close() }()
	_, _ = io.Copy(c, c)
}

// REQ-CT-0014, REQ-TS-0177: the helpers tell the cable the traffic took, and each one fails when
// the traffic took the other cable.
func TestAssertTrafficOnCable(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, _, used := pair(b)
		x := b.Node("x")
		idle := b.Cable(a, "v9", x, "v8")
		w := b.Watch(used, idle)
		sendUDP(t, a, wan(1), netip.AddrPortFrom(wan(2), 9), 4, 100)
		netns.AssertTrafficOn(t, w, used, 4*142)
		netns.AssertNoTrafficOn(t, w, idle)
		for name, fn := range map[string]func(testing.TB){
			"traffic on the idle cable":  func(tb testing.TB) { netns.AssertTrafficOn(tb, w, idle, 1) },
			"no traffic on the used one": func(tb testing.TB) { netns.AssertNoTrafficOn(tb, w, used) },
		} {
			rec := host.NewRecorder(t)
			rec.Run(fn)
			if !rec.Failed() {
				t.Errorf("asserting %s did not fail", name)
			}
		}
	})
}

// 5.4.2, 5.6.4: a tap made in a node is a tun-kind link, up, for a guest's NIC.
func TestTapInNode(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		n := b.Node("lan")
		b.Tap(n, "tapg0")
		if l := n.Link("tapg0"); l.Kind != "tun" || !l.Up() {
			t.Fatalf("tap: kind %q up %v", l.Kind, l.Up())
		}
		for i := range 2 {
			if l := n.Link("lo"); !l.Up() {
				t.Fatalf("lo of the node is down (%s)", strconv.Itoa(i))
			}
		}
	})
}
