package netns_test

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/fakesys"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

func pings(t *testing.T, from *netns.Node, to netip.Addr) {
	t.Helper()
	if got, err := from.Ping(tier.RealDeadline(t, hangLimit), to, 2); err != nil || got != 2 {
		t.Errorf("%s to %v: %d replies, %v", from.Name(), to, got, err)
	}
}

// REQ-RM-1354, REQ-RE-0201 (routed): in RouterBox a LAN client reaches the box and, through the
// box and the ISP, the internet server; the internet node reaches the ISP side; each cable on
// the way counts the traffic; every address is reserved.
func TestRouterBoxTopology(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		r := netns.RouterBox(b, 2)
		w := b.Watch(r.Cables[0], r.WAN, r.Upstream, r.Cables[1])
		pings(t, r.Clients[0], r.BoxAddr)
		pings(t, r.Clients[0], r.Server)
		pings(t, r.Internet, r.Gateway)
		for _, c := range []*netns.Cable{r.Cables[0], r.WAN, r.Upstream} {
			netns.AssertTrafficOn(t, w, c, 2*98)
		}
		for _, a := range append(append([]netip.Addr{}, r.Addrs...), r.BoxAddr, r.BoxWAN, r.Gateway, r.Server, r.PeerAddr) {
			if !reserved.IsReserved(a) {
				t.Errorf("%v is not reserved", a)
			}
		}
	})
}

// REQ-RE-0201 (bridged): a client on one side of the bridged box reaches the router on the other
// at layer 2, by the counters of both cables.
func TestBridgeBoxTopology(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		bb := netns.BridgeBox(b)
		w := b.Watch(bb.ClientSide, bb.RouterSide)
		pings(t, bb.Client, bb.RouterAddr)
		netns.AssertTrafficOn(t, w, bb.ClientSide, 2*98)
		netns.AssertTrafficOn(t, w, bb.RouterSide, 2*98)
	})
}

// REQ-RE-0214: the tunnel peer behind the internet node reaches the box's WAN address only
// through the internet node, and has no route to the LAN.
func TestTunnelPeerTopology(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		r := netns.RouterBox(b, 1)
		w := b.Watch(r.PeerCable, r.Upstream, r.WAN)
		pings(t, r.Peer, r.BoxWAN)
		for _, c := range []*netns.Cable{r.PeerCable, r.Upstream, r.WAN} {
			netns.AssertTrafficOn(t, w, c, 2*98)
		}
		to := netip.AddrPortFrom(r.Addrs[0], 9)
		if err := r.Peer.Do(func() error { _, err := net.Dial("udp", to.String()); return err }); !errors.Is(err, syscall.ENETUNREACH) {
			t.Errorf("peer to the LAN client: %v, want ENETUNREACH", err)
		}
	})
}

// REQ-RE-0215: a LAN client whose only route is the LAN reaches the box (its proxy) but cannot
// dial an internet server directly.
func TestProxyClientTopology(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, client := b.Node("box"), b.Node("client")
		b.Cable(client, "eth0", box, "lan0")
		lan := netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 129), 25)
		b.Addr(box, "lan0", lan)
		b.Addr(client, "eth0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 130), 25))
		at := netip.AddrPortFrom(lan.Addr(), 3128)
		tcpServe(t, box, at)
		if err := tcpDial(t, client, at); err != nil {
			t.Errorf("client to the box's proxy port: %v", err)
		}
		far := netip.AddrPortFrom(reserved.IPv4(reserved.BlockInternet, 1), 80)
		err := client.Do(func() error { _, err := net.Dial("tcp", far.String()); return err })
		if !errors.Is(err, syscall.ENETUNREACH) {
			t.Errorf("client straight to %v: %v, want ENETUNREACH", far, err)
		}
	})
}

// REQ-RM-0183 (netns half): pulling the wired cable of TwoUplinks leaves the "USB" cable carrying
// the box's traffic, by counters.
func TestTwoUplinksFailover(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		u := netns.TwoUplinks(b)
		to := netip.AddrPortFrom(u.Server, 9)
		w := b.Watch(u.Wired, u.USB)
		sendUDP(t, u.Box, netip.Addr{}, to, 3, 100)
		netns.AssertTrafficOn(t, w, u.Wired, 3*142)
		netns.AssertNoTrafficOn(t, w, u.USB)
		b.Pull(u.Wired)
		w = b.Watch(u.Wired, u.USB)
		sendUDP(t, u.Box, netip.Addr{}, to, 3, 100)
		netns.AssertTrafficOn(t, w, u.USB, 3*142)
		netns.AssertNoTrafficOn(t, w, u.Wired)
	})
}

// REQ-RM-0183 (netns half): the box's second uplink in TwoUplinks has the name of fakesys's USB
// tether, so the fakesys tree gives the bed's link its USB driver facts (rndis_host); F-04d's
// hardware detection runs on that pair in its owner's tests.
func TestUsbUplinkMatchesFakesysTree(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		u := netns.TwoUplinks(b)
		if l := u.Box.Link(netns.USBLink); l.Kind != "veth" {
			t.Fatalf("%s kind %q", netns.USBLink, l.Kind)
		}
		deb, err := fakesys.ByName("edge-uplink-devices") // the edge devices are their own profile on main (F-06a round 2)
		if err != nil {
			t.Fatal(err)
		}
		c, err := deb.Clock(time.Date(2026, time.November, 12, 6, 0, 0, 0, time.UTC), nil)
		if err != nil {
			t.Fatal(err)
		}
		tr := deb.Materialize(t, c)
		dev, err := filepath.EvalSymlinks(tr.Path("/sys/class/net/" + netns.USBLink))
		if err != nil {
			t.Fatal(err)
		}
		drv, err := os.Readlink(filepath.Join(dev, "..", "..", "driver"))
		if err != nil || filepath.Base(drv) != "rndis_host" {
			t.Fatalf("driver of %s in the tree: %q %v", netns.USBLink, drv, err)
		}
	})
}

// REQ-TS-0200, REQ-CL-0330 (topology): in RogueDHCP a DHCP-shaped broadcast of the client, from
// 0.0.0.0:68 to 255.255.255.255:67 on its link, crosses both cables of the box's bridge and
// reaches a socket on port 67 of the second server (the DHCP fakes of F-06d run on these nodes).
// The client has no address, so no ARP frame is sent: what the counters see is the datagram.
func TestRogueDHCPTopology(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		r := netns.RogueDHCP(b)
		got := receiveIn(t, r.Rogue, netip.AddrPortFrom(netip.IPv4Unspecified(), 67), 1)
		w := b.Watch(r.ClientSide, r.RogueSide)
		sendDiscover(t, r.Client, "eth0")
		if n := <-got; n != 1 {
			t.Fatalf("the second server's port 67 received %d datagrams", n)
		}
		const frame uint64 = 14 + 20 + 8 + uint64(len("discover"))
		netns.AssertTrafficOn(t, w, r.ClientSide, frame)
		netns.AssertTrafficOn(t, w, r.RogueSide, frame)
	})
}

// sendDiscover sends "discover" from 0.0.0.0:68 to the limited broadcast 255.255.255.255:67 on
// the link (SO_BINDTODEVICE, SO_BROADCAST), as a DHCP client without an address does.
func sendDiscover(t *testing.T, n *netns.Node, link string) {
	t.Helper()
	var pc net.PacketConn
	from := netip.AddrPortFrom(netip.IPv4Unspecified(), 68)
	if err := n.Do(func() (err error) { pc, err = net.ListenPacket("udp4", from.String()); return err }); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pc.Close() }()
	raw, err := pc.(*net.UDPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var serr error
	if err := raw.Control(func(fd uintptr) {
		serr = errors.Join(unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST, 1),
			unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, link))
	}); err != nil || serr != nil {
		t.Fatalf("socket options: %v %v", err, serr)
	}
	limited := netip.AddrPortFrom(netip.AddrFrom4([4]byte{0xff, 0xff, 0xff, 0xff}), 67)
	if _, err := pc.WriteTo([]byte("discover"), net.UDPAddrFromAddrPort(limited)); err != nil {
		t.Fatal(err)
	}
}

// 5.4.7: with the kernel's module files saying a kind's module is neither loaded nor built in,
// every builder that would make the kernel load one ends the test "not run: module ... not
// loaded" before it makes anything: the link kinds, netem, the tap, and both nf_tables calls; and
// a rule set with a reject rule, on a kernel that has nf_tables but not nft_reject_inet.
func TestModuleCheckRefusesUnloadedKind(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		x := b.Node("x")
		b.Cable(b.Main(), "v0", x, "v1")
		table := nl.NftTable{Family: unix.NFPROTO_INET, Name: "t", Chains: []nl.NftChain{{Name: "input", Hook: unix.NF_INET_LOCAL_IN, Policy: nl.VerdictAccept}}}
		rejecting := nl.NftTable{Family: unix.NFPROTO_INET, Name: "r", Chains: []nl.NftChain{{Name: "input", Hook: unix.NF_INET_LOCAL_IN,
			Policy: nl.VerdictAccept, Rules: []nl.NftRule{{L4Proto: unix.IPPROTO_TCP, DPort: 22, Reject: true}}}}}
		for _, c := range []struct {
			builder, module string
			call            func(v *netns.Bed)
		}{
			{"Cable", "veth", func(v *netns.Bed) { v.Cable(b.Main(), "c0", x, "c1") }},
			{"Bridge", "bridge", func(v *netns.Bed) { v.Bridge(x, "br0", "v1") }},
			{"VLANBridge", "bridge", func(v *netns.Bed) { v.VLANBridge(x, "br1", "v1") }},
			{"Dummy", "dummy", func(v *netns.Bed) { v.Dummy(x, "dum0") }},
			{"VLAN", "8021q", func(v *netns.Bed) { v.VLAN(x, "v1", "vl7", 7) }},
			{"Macvlan", "macvlan", func(v *netns.Bed) { v.Macvlan(x, "v1", "mv0", nl.MacvlanBridge) }},
			{"Impair", "sch_netem", func(v *netns.Bed) { v.Impair(x, "v1", nl.Netem{Delay: time.Millisecond}) }},
			{"Tap", "tun", func(v *netns.Bed) { v.Tap(x, "tap0") }},
			{"Nft", "nf_tables", func(v *netns.Bed) { v.Nft(x, table) }},
			{"NftTables", "nf_tables", func(v *netns.Bed) { v.NftTables(x, unix.NFPROTO_INET) }},
			{"Nft with a reject rule", "nft_reject_inet", func(v *netns.Bed) { v.Nft(x, rejecting) }},
		} {
			rec := host.NewRecorder(t)
			loaded := ""
			if c.module == "nft_reject_inet" {
				loaded = "nf_tables 368640 0 - Live 0x0000000000000000\n"
			}
			view := b.WithModules(rec, loaded, "")
			rec.Run(func(testing.TB) { c.call(view) })
			if !rec.Skipped() || rec.Failed() || !containsLog(rec.Logs(), "reason=module-not-loaded", "module "+c.module+" not loaded") {
				t.Errorf("%s: skipped %v failed %v logs %q", c.builder, rec.Skipped(), rec.Failed(), rec.Logs())
			}
		}
		if got := linkNames(x.Links()); strings.Join(got, ",") != "lo,v1" {
			t.Errorf("links were made in x: %v", got)
		}
		if l := x.Link("v1"); l.Master != 0 {
			t.Errorf("v1 was enslaved to %d", l.Master)
		}
		if got := linkNames(b.Main().Links()); strings.Join(got, ",") != "lo,v0" {
			t.Errorf("links were made in the bed: %v", got)
		}
		if tabs := b.NftTables(x, unix.NFPROTO_INET); len(tabs) != 0 {
			t.Errorf("nf_tables tables in x: %v", tabs)
		}
	})
}

// 5.4.7: with the module built in, the same builder makes the cable.
func TestModuleCheckAllowsLoadedKind(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		x := b.Node("x")
		rec := host.NewRecorder(t)
		view := b.WithModules(rec, "", "kernel/drivers/net/veth.ko\n")
		rec.Run(func(testing.TB) { view.Cable(b.Main(), "v0", x, "v1") })
		if rec.Skipped() || rec.Failed() {
			t.Fatalf("skipped %v failed %v %q", rec.Skipped(), rec.Failed(), rec.Errors())
		}
		if l := x.Link("v1"); !l.Up() {
			t.Fatal("v1 is down")
		}
	})
}

func containsLog(logs []string, parts ...string) bool {
	for _, l := range logs {
		n := 0
		for _, p := range parts {
			if strings.Contains(l, p) {
				n++
			}
		}
		if n == len(parts) {
			return true
		}
	}
	return false
}

// Q4, F-04e 6.4 (5.4.4, run N-arm): an arm64 and an arm v7 binary, started under qemu-*-static
// inside a node the amd64 bed made, see only lo and their cable end, open NETLINK_ROUTE and reach
// a server on the other node. Without the probes (run N) the test is not run, with the reason.
func TestArmBinaryInHostMadeNamespace(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(b *netns.Bed) {
		probes := b.ArmProbes()
		a, z, _ := pair(b)
		at := netip.AddrPortFrom(wan(2), 7)
		tcpServe(t, z, at)
		for _, p := range probes {
			res := a.Exec(p.Path, "-dial", at.String())
			want := "arch " + p.Arch + "\nlinks lo,v0\ndial ok\n"
			if !res.Passed() || string(res.Output) != want {
				t.Errorf("%s: exit %d %v, output %q, want %q", p.Path, res.ExitCode, res.Err, res.Output, want)
			}
		}
	})
}
