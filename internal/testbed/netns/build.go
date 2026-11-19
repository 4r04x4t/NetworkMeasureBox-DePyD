package netns

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
)

// ifNamePattern is the form of a link name the builders accept (IFNAMSIZ is 16 with the NUL).
const ifNamePattern = `^[a-z][a-z0-9_-]{0,14}$`

// maxCables keeps the cable number inside one MAC octet.
const maxCables = 255

// Cable is a veth pair: end A in one node, end Z in another (5.4.2).
type Cable struct {
	A, Z     *Node
	IfA, IfZ string
	index    int
}

func (c *Cable) String() string {
	return fmt.Sprintf("%s:%s<->%s:%s", c.A.name, c.IfA, c.Z.name, c.IfZ)
}

func (b *Bed) checkIf(names ...string) {
	b.t.Helper()
	for _, n := range names {
		if !regexp.MustCompile(ifNamePattern).MatchString(n) {
			b.t.Fatalf("netns: link name %q is not of the form %s", n, ifNamePattern)
		}
	}
}

func mac(s string) net.HardwareAddr {
	m, _ := net.ParseMAC(s)
	return m
}

// Cable joins two nodes with a veth pair, both ends up, with reserved MAC addresses
// 02:00:00:<node>:<cable>:<end>. The Z end is made directly in its node (IFLA_NET_NS_FD).
func (b *Bed) Cable(a *Node, ifA string, z *Node, ifZ string) *Cable {
	b.t.Helper()
	b.checkIf(ifA, ifZ)
	b.needKind("veth")
	b.mu.Lock()
	b.cables++
	idx := b.cables
	b.mu.Unlock()
	if idx > maxCables || a.index > 255 || z.index > 255 {
		b.t.Fatalf("netns: more than %d cables or 255 nodes", maxCables)
	}
	endA := nl.End{Name: ifA, MAC: mac(reserved.MAC(a.index, idx, 1))}
	endZ := nl.End{Name: ifZ, MAC: mac(reserved.MAC(z.index, idx, 2))}
	if err := a.rt.AddVeth(endA, endZ, z.fd); err != nil {
		b.t.Fatalf("netns: cable %s:%s-%s:%s: %v", a.name, ifA, z.name, ifZ, err)
	}
	b.setUp(a, ifA, true)
	b.setUp(z, ifZ, true)
	return &Cable{A: a, Z: z, IfA: ifA, IfZ: ifZ, index: idx}
}

func (b *Bed) setUp(n *Node, ifname string, up bool) {
	b.t.Helper()
	l := n.Link(ifname)
	if err := n.rt.SetUp(l.Index, up); err != nil {
		b.t.Fatalf("netns: %s:%s: %v", n.name, ifname, err)
	}
}

// Bridge makes a bridge in a node, enslaves the given links of that node and sets all up.
func (b *Bed) Bridge(n *Node, name string, ports ...string) {
	b.t.Helper()
	b.bridge(n, name, false, ports)
}

// VLANBridge is Bridge with VLAN filtering on (IFLA_BR_VLAN_FILTERING; every port starts in the
// kernel's default VLAN 1, untagged).
func (b *Bed) VLANBridge(n *Node, name string, ports ...string) {
	b.t.Helper()
	b.bridge(n, name, true, ports)
}

func (b *Bed) bridge(n *Node, name string, vlanFiltering bool, ports []string) {
	b.t.Helper()
	b.checkIf(append([]string{name}, ports...)...)
	b.needKind("bridge")
	if err := n.rt.AddBridge(nl.End{Name: name}, vlanFiltering); err != nil {
		b.t.Fatalf("netns: bridge %s:%s: %v", n.name, name, err)
	}
	br := n.Link(name)
	for _, p := range ports {
		if err := n.rt.SetMaster(n.Link(p).Index, uint32(br.Index)); err != nil { // #nosec G115 -- a link index is positive
			b.t.Fatalf("netns: port %s of %s:%s: %v", p, n.name, name, err)
		}
	}
	b.setUp(n, name, true)
}

// Addr adds an address with its prefix to a link. Only reserved addresses are accepted
// (REQ-RM-1102).
func (b *Bed) Addr(n *Node, ifname string, p netip.Prefix) {
	b.t.Helper()
	if !reserved.IsReserved(p.Addr()) || p.Addr().IsLoopback() {
		b.t.Fatalf("netns: %v is not a reserved test address", p)
	}
	if err := n.rt.AddAddr(n.Link(ifname).Index, p); err != nil {
		b.t.Fatalf("netns: %s:%s: %v", n.name, ifname, err)
	}
}

// Route adds a route in a node: to dst through the gateway via (dst 0.0.0.0/0 or ::/0 is the
// default route). Destination and gateway must be reserved or the default.
func (b *Bed) Route(n *Node, dst netip.Prefix, via netip.Addr) {
	b.t.Helper()
	b.route(n, nl.Route{Dst: dst, Via: via})
}

// RouteMetric is Route with a metric, for nodes with several uplinks.
func (b *Bed) RouteMetric(n *Node, dst netip.Prefix, via netip.Addr, metric uint32) {
	b.t.Helper()
	b.route(n, nl.Route{Dst: dst, Via: via, Metric: metric})
}

func (b *Bed) route(n *Node, r nl.Route) {
	b.t.Helper()
	if (r.Dst.Bits() != 0 && !reserved.IsReserved(r.Dst.Addr())) || !reserved.IsReserved(r.Via) {
		b.t.Fatalf("netns: route %v via %v is not between reserved test addresses", r.Dst, r.Via)
	}
	if err := n.rt.AddRoute(r); err != nil {
		b.t.Fatalf("netns: %s: %v", n.name, err)
	}
}

// Pull sets the Z end of the cable down: the A end then shows no carrier, as a pulled cable
// does (N-01's hot-plug).
func (b *Bed) Pull(c *Cable) {
	b.t.Helper()
	b.setUp(c.Z, c.IfZ, false)
}

// Plug sets the Z end up again: the A end gets its carrier back.
func (b *Bed) Plug(c *Cable) {
	b.t.Helper()
	b.setUp(c.Z, c.IfZ, true)
}

// Impair puts a netem qdisc on a link's outgoing side (delay, jitter, loss, duplication,
// reordering, rate).
func (b *Bed) Impair(n *Node, ifname string, ne nl.Netem) {
	b.t.Helper()
	b.needKind("netem")
	if err := n.rt.AddNetem(n.Link(ifname).Index, ne); err != nil {
		b.t.Fatalf("netns: impairing %s:%s: %v", n.name, ifname, err)
	}
}

// Counters reads the IFLA_STATS64 byte and packet counters of a link (REQ-TS-0177).
func (b *Bed) Counters(n *Node, ifname string) nl.Stats {
	b.t.Helper()
	l := n.Link(ifname)
	if !l.HasStats {
		b.t.Fatalf("netns: %s:%s has no IFLA_STATS64", n.name, ifname)
	}
	return l.Stats
}

// Tap makes a persistent tap device in a node and sets it up, for a guest's NIC (5.6.4).
func (b *Bed) Tap(n *Node, name string) {
	b.t.Helper()
	b.checkIf(name)
	b.needKind("tap")
	err := n.Do(func() error {
		fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("netns: /dev/net/tun: %w", err)
		}
		defer func() { _ = unix.Close(fd) }()
		ifr, err := unix.NewIfreq(name)
		if err != nil {
			return err
		}
		ifr.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
		if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
			return fmt.Errorf("netns: TUNSETIFF %s: %w", name, err)
		}
		return unix.IoctlSetInt(fd, unix.TUNSETPERSIST, 1)
	})
	if err != nil {
		b.t.Fatalf("netns: tap %s:%s: %v", n.name, name, err)
	}
	b.setUp(n, name, true)
}

// Nft applies an nf_tables table in the node in one transaction (5.4.4: nf_tables works in a
// network namespace owned by the bed's user namespace; F-04d 4.15 †).
func (b *Bed) Nft(n *Node, t nl.NftTable) {
	b.t.Helper()
	b.needKind("nftables")
	for _, c := range t.Chains {
		for _, r := range c.Rules {
			if r.Reject {
				b.needKind("nft-reject")
			}
		}
	}
	err := n.Do(func() error {
		c, err := nl.Dial(unix.NETLINK_NETFILTER)
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		return c.ApplyNft(t)
	})
	if err != nil {
		b.t.Fatalf("netns: nf_tables in %s: %v", n.name, err)
	}
}

// NftTables lists the names of the node's nf_tables tables of a family. Opening the
// NETLINK_NETFILTER socket can make the kernel load nfnetlink and nf_tables, so the module check
// comes first, as for Nft.
func (b *Bed) NftTables(n *Node, family uint8) []string {
	b.t.Helper()
	b.needKind("nftables")
	var names []string
	err := n.Do(func() error {
		c, err := nl.Dial(unix.NETLINK_NETFILTER)
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		names, err = c.NftTableNames(family)
		return err
	})
	if err != nil {
		b.t.Fatalf("netns: nf_tables tables of %s: %v", n.name, err)
	}
	return names
}
