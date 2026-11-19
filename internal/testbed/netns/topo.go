package netns

import (
	"net/netip"

	"nmb/internal/testbed/reserved"
)

// The standard topologies (5.4.2), each used by several packages. Addresses are reserved
// (5.4.6): the box's WAN side and LAN in 192.0.2.0/24 (WAN link 192.0.2.0/28, second uplink
// 192.0.2.16/28, LAN 192.0.2.128/25), the ISP side 198.51.100.0/24, the "internet" servers and a
// tunnel peer in 203.0.113.0/24.

func v4(b reserved.Block, n, bits int) netip.Prefix {
	return netip.PrefixFrom(reserved.IPv4(b, n), bits)
}

func defaultRoute() netip.Prefix { return netip.PrefixFrom(netip.IPv4Unspecified(), 0) }

// Addresses of the topologies.
func boxWAN() netip.Prefix         { return v4(reserved.BlockBoxWAN, 2, 28) }
func ispWAN() netip.Prefix         { return v4(reserved.BlockBoxWAN, 1, 28) }
func boxUSB() netip.Prefix         { return v4(reserved.BlockBoxWAN, 18, 28) }
func ispUSB() netip.Prefix         { return v4(reserved.BlockBoxWAN, 17, 28) }
func boxLAN() netip.Prefix         { return v4(reserved.BlockBoxWAN, 129, 25) }
func lanClient(i int) netip.Prefix { return v4(reserved.BlockBoxWAN, 130+i, 25) }
func ispUp() netip.Prefix          { return v4(reserved.BlockISP, 1, 24) }
func internetDown() netip.Prefix   { return v4(reserved.BlockISP, 2, 24) }
func server() netip.Prefix         { return v4(reserved.BlockInternet, 1, 32) }
func internetToPeer() netip.Prefix { return v4(reserved.BlockInternet, 129, 25) }
func peerAddr() netip.Prefix       { return v4(reserved.BlockInternet, 130, 25) }

// LanTopo is a box and LAN clients on the box's LAN bridge br-lan.
type LanTopo struct {
	Box     *Node
	Clients []*Node
	Cables  []*Cable // one per client, client end A, box end Z (lanN)
	BoxAddr netip.Addr
	Addrs   []netip.Addr // the clients' addresses
}

// Lan is a box with n LAN clients (n 1 to 8) on its bridge; each client's default route is the
// box (REQ-TS-0199: a LAN client is a veth with one end in a namespace).
func Lan(b *Bed, n int) *LanTopo {
	b.t.Helper()
	if n < 1 || n > 8 {
		b.t.Fatalf("netns.Lan(%d): 1 to 8 clients", n)
	}
	l := &LanTopo{Box: b.Node("box"), BoxAddr: boxLAN().Addr()}
	var ports []string
	for i := range n {
		c := b.Node("client" + string(rune('0'+i)))
		port := "lan" + string(rune('0'+i))
		l.Cables = append(l.Cables, b.Cable(c, "eth0", l.Box, port))
		b.Addr(c, "eth0", lanClient(i))
		b.Route(c, defaultRoute(), l.BoxAddr)
		l.Clients = append(l.Clients, c)
		l.Addrs = append(l.Addrs, lanClient(i).Addr())
		ports = append(ports, port)
	}
	b.Bridge(l.Box, "br-lan", ports...)
	b.Addr(l.Box, "br-lan", boxLAN())
	return l
}

// RouterBoxTopo is a box with a LAN, a WAN cable to an ISP node and an internet node behind it
// with a server address and a tunnel peer.
type RouterBoxTopo struct {
	*LanTopo
	ISP, Internet, Peer      *Node
	WAN, Upstream, PeerCable *Cable
	Server, BoxWAN, Gateway  netip.Addr
	PeerAddr                 netip.Addr
}

// RouterBox is the box between a LAN and the ISP (5.4.2): the fakes of F-06d run on the ISP node
// (DHCP, PPPoE, DNS, HTTP) and on the internet node; the box and the ISP forward.
func RouterBox(b *Bed, clients int) *RouterBoxTopo {
	b.t.Helper()
	r := &RouterBoxTopo{LanTopo: Lan(b, clients), ISP: b.Node("isp"), Internet: b.Node("internet"),
		Server: server().Addr(), BoxWAN: boxWAN().Addr(), Gateway: ispWAN().Addr()}
	r.WAN = b.Cable(r.Box, "wan0", r.ISP, "down0")
	b.Addr(r.Box, "wan0", boxWAN())
	b.Addr(r.ISP, "down0", ispWAN())
	r.Upstream = b.Cable(r.ISP, "up0", r.Internet, "eth0")
	b.Addr(r.ISP, "up0", ispUp())
	b.Addr(r.Internet, "eth0", internetDown())
	b.Addr(r.Internet, "lo", server())
	b.Route(r.Box, defaultRoute(), r.Gateway)
	b.Route(r.ISP, boxLAN().Masked(), r.BoxWAN)
	b.Route(r.ISP, netip.PrefixFrom(r.Server, 24).Masked(), internetDown().Addr())
	b.Route(r.Internet, defaultRoute(), ispUp().Addr())
	r.Peer = b.Node("peer")
	r.PeerCable = b.Cable(r.Peer, "eth0", r.Internet, "peer0")
	b.Addr(r.Internet, "peer0", internetToPeer())
	b.Addr(r.Peer, "eth0", peerAddr())
	r.PeerAddr = peerAddr().Addr()
	b.Route(r.Peer, boxWAN().Masked(), internetToPeer().Addr())
	for _, n := range []*Node{r.Box, r.ISP, r.Internet} {
		n.Sysctl("net/ipv4/ip_forward", "1")
	}
	return r
}

// BridgeBoxTopo is a box whose two ports are bridged: a client on one side, a router on the other.
type BridgeBoxTopo struct {
	Box, Client, Router    *Node
	ClientSide, RouterSide *Cable
	ClientAddr, RouterAddr netip.Addr
}

// BridgeBox is the box in bridge mode (REQ-RE-0201): its ports p1 and p2 bridged at layer 2.
func BridgeBox(b *Bed) *BridgeBoxTopo {
	b.t.Helper()
	t := &BridgeBoxTopo{Box: b.Node("box"), Client: b.Node("client"), Router: b.Node("router"),
		ClientAddr: lanClient(0).Addr(), RouterAddr: boxLAN().Addr()}
	t.ClientSide = b.Cable(t.Client, "eth0", t.Box, "p1")
	t.RouterSide = b.Cable(t.Router, "eth0", t.Box, "p2")
	b.Bridge(t.Box, "br0", "p1", "p2")
	b.Addr(t.Client, "eth0", lanClient(0))
	b.Addr(t.Router, "eth0", boxLAN())
	return t
}

// TwoUplinksTopo is a box with a wired uplink and a second ("USB") uplink to the ISP.
type TwoUplinksTopo struct {
	Box, ISP, Internet *Node
	Wired, USB         *Cable
	Server             netip.Addr
}

// USBLink is the box's end of the second uplink: the name of fakesys's USB tether edge device.
const USBLink = "usb0"

// TwoUplinks is the box with two uplinks for failover (5.4.2): default routes over the wired
// link (metric 10) and the USB link (metric 20); routes over a link without carrier are ignored.
func TwoUplinks(b *Bed) *TwoUplinksTopo {
	b.t.Helper()
	u := &TwoUplinksTopo{Box: b.Node("box"), ISP: b.Node("isp"), Internet: b.Node("internet"), Server: server().Addr()}
	u.Wired = b.Cable(u.Box, "wan0", u.ISP, "down0")
	u.USB = b.Cable(u.Box, USBLink, u.ISP, "down1")
	b.Addr(u.Box, "wan0", boxWAN())
	b.Addr(u.ISP, "down0", ispWAN())
	b.Addr(u.Box, USBLink, boxUSB())
	b.Addr(u.ISP, "down1", ispUSB())
	b.Cable(u.ISP, "up0", u.Internet, "eth0")
	b.Addr(u.ISP, "up0", ispUp())
	b.Addr(u.Internet, "eth0", internetDown())
	b.Addr(u.Internet, "lo", server())
	u.Box.Sysctl("net/ipv4/conf/all/ignore_routes_with_linkdown", "1")
	b.RouteMetric(u.Box, defaultRoute(), ispWAN().Addr(), 10)
	b.RouteMetric(u.Box, defaultRoute(), ispUSB().Addr(), 20)
	b.Route(u.Internet, defaultRoute(), ispUp().Addr())
	u.ISP.Sysctl("net/ipv4/ip_forward", "1")
	return u
}

// RogueDHCPTopo is a LAN with the box and a second ("rogue") server on the box's bridge and a
// client without an address: the shape for REQ-TS-0200's second DHCP server (fakes from F-06d).
type RogueDHCPTopo struct {
	Box, Rogue, Client    *Node
	ClientSide, RogueSide *Cable
	BoxAddr, RogueAddr    netip.Addr
}

// RogueDHCP builds that LAN; the DHCP fakes of F-06d listen on the box and on the rogue node.
func RogueDHCP(b *Bed) *RogueDHCPTopo {
	b.t.Helper()
	r := &RogueDHCPTopo{Box: b.Node("box"), Rogue: b.Node("rogue"), Client: b.Node("client"),
		BoxAddr: boxLAN().Addr(), RogueAddr: lanClient(10).Addr()}
	r.ClientSide = b.Cable(r.Client, "eth0", r.Box, "lan0")
	r.RogueSide = b.Cable(r.Rogue, "eth0", r.Box, "lan1")
	b.Bridge(r.Box, "br-lan", "lan0", "lan1")
	b.Addr(r.Box, "br-lan", boxLAN())
	b.Addr(r.Rogue, "eth0", lanClient(10))
	return r
}
