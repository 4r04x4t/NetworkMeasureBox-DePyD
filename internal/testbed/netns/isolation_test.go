package netns_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

func linkNames(links []nl.Link) []string {
	var out []string
	for _, l := range links {
		out = append(out, l.Name)
	}
	sort.Strings(out)
	return out
}

// sysClassNet lists the interfaces in /sys/class/net (symbolic links; the bonding module's
// bonding_masters file is no interface).
func sysClassNet(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("/sys/class/net")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Isolation, 5.4.1 point 3: a netlink link dump and /sys/class/net in the bed show only lo and
// the bed's own cable end, the other node only lo and its end; nothing of the host's interfaces.
func TestNoHostInterfaceVisible(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		onlyLinks(t, b, []string{"lo"})
		x := b.Node("x")
		b.Cable(b.Main(), "v0", x, "v1")
		onlyLinks(t, b, []string{"lo", "v0"})
		if got := linkNames(x.Links()); !slices.Equal(got, []string{"lo", "v1"}) {
			t.Errorf("netlink in node x: %v", got)
		}
	})
}

func onlyLinks(t *testing.T, b *netns.Bed, want []string) {
	t.Helper()
	if got := linkNames(b.Main().Links()); !slices.Equal(got, want) {
		t.Errorf("netlink in the bed: %v, want %v", got, want)
	}
	if got := sysClassNet(t); !slices.Equal(got, want) {
		t.Errorf("/sys/class/net in the bed: %v, want %v (a sysfs that is not the bed's own shows the host's)", got, want)
	}
}

// procNetRouteEntries counts the IPv4 routes of /proc/net/route (main table) after its header.
func procNetRouteEntries(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(b)), "\n")) - 1
}

func mainUnicast(routes []nl.RouteInfo) []nl.RouteInfo {
	var out []nl.RouteInfo
	for _, r := range routes {
		if r.Table == unix.RT_TABLE_MAIN && r.Type == unix.RTN_UNICAST {
			out = append(out, r)
		}
	}
	return out
}

// Isolation, 5.4.1 point 3: a fresh bed has no route out; a datagram has nowhere to go; with
// the bed's own default route the datagrams show on that cable and nowhere else the bed sees;
// a cable end cannot be moved into the parent's network namespace (the parent has no pid in the
// bed's PID namespace, and a nested user namespace cannot change the bed's); and the bed's user
// and network namespaces are not the parent's.
func TestNoHostRouteOrPacketLeaves(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		m := b.Main()
		if n := procNetRouteEntries(t); n != 0 {
			t.Errorf("/proc/net/route of a fresh bed has %d routes", n)
		}
		onlyKernelIPv6Entries(t)
		if r := mainUnicast(m.Routes(unix.AF_INET)); len(r) != 0 {
			t.Errorf("IPv4 routes in a fresh bed: %+v", r)
		}
		if r := mainUnicast(m.Routes(unix.AF_INET6)); len(r) != 0 {
			t.Errorf("IPv6 routes in a fresh bed: %+v", r)
		}
		far := netip.AddrPortFrom(reserved.IPv4(reserved.BlockInternet, 1), 9)
		if _, err := net.Dial("udp", far.String()); !errors.Is(err, syscall.ENETUNREACH) {
			t.Errorf("UDP to %v without a route: %v, want ENETUNREACH", far, err)
		}
		datagramsTakeTheBedsCable(t, b, far)
		movesRefused(t, b)
		user, netID := b.ParentNamespaces()
		if netns.NSID(t, "user") == user || netns.NSID(t, "net") == netID {
			t.Errorf("the bed shares a namespace with its parent (user %s, net %s)", user, netID)
		}
	}, netns.Role("mover", func(t testing.TB) []byte { return moverRole(t) }))
}

// rtfReject is RTF_REJECT of linux/ipv6_route.h (the flags column of /proc/net/ipv6_route).
const rtfReject = 0x0200

// onlyKernelIPv6Entries: /proc/net/ipv6_route of a fresh bed holds the kernel's two reject
// entries (::/0 on lo, flag RTF_REJECT, one per table) and, as lo is up, ::1/128 on lo; nothing
// else (brief 5.4.1 point 3, 8.4).
func onlyKernelIPv6Entries(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("/proc/net/ipv6_route")
	if err != nil {
		t.Fatal(err)
	}
	const zero, loopback = "00000000000000000000000000000000", "00000000000000000000000000000001"
	rejects := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		if len(f) != 10 {
			t.Errorf("/proc/net/ipv6_route line %q", line)
			continue
		}
		flags, err := strconv.ParseUint(f[8], 16, 32)
		switch {
		case err == nil && f[9] == "lo" && f[0] == zero && f[1] == "00" && flags&rtfReject != 0:
			rejects++
		case f[9] == "lo" && f[0] == loopback && f[1] == "80":
		default:
			t.Errorf("/proc/net/ipv6_route of a fresh bed has %q", line)
		}
	}
	if rejects != 2 {
		t.Errorf("/proc/net/ipv6_route of a fresh bed has %d reject entries on lo, want the kernel's 2", rejects)
	}
}

// datagramsTakeTheBedsCable sends five datagrams to far over the bed's default route; node x,
// at the far end of the cable, owns far and receives them, so the counters are read only after
// every datagram crossed (no wait on neighbour resolution).
func datagramsTakeTheBedsCable(t *testing.T, b *netns.Bed, far netip.AddrPort) {
	t.Helper()
	m, x := b.Main(), b.Node("x")
	c := b.Cable(m, "v0", x, "v1")
	b.Addr(m, "v0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 1), 24))
	b.Addr(x, "v1", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 2), 24))
	b.Addr(x, "lo", netip.PrefixFrom(far.Addr(), 32))
	b.Route(m, netip.MustParsePrefix("0.0.0.0/0"), reserved.IPv4(reserved.BlockBoxWAN, 2))
	got := receiveIn(t, x, far, 5)
	loBefore := b.Counters(m, "lo")
	w := b.Watch(c)
	conn, err := net.Dial("udp", far.String())
	if err != nil {
		t.Fatalf("with a default route: %v", err)
	}
	defer func() { _ = conn.Close() }()
	for i := range 5 {
		if _, err := conn.Write([]byte("datagram " + strconv.Itoa(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if n := <-got; n != 5 {
		t.Fatalf("node x received %d of the 5 datagrams", n)
	}
	if tr := w.Traffic(c); tr.ZPackets < 5 {
		t.Errorf("the bed's cable saw %d packets at its far end, want the 5 datagrams", tr.ZPackets)
	}
	if lo := b.Counters(m, "lo"); lo.TxPackets != loBefore.TxPackets {
		t.Errorf("lo sent %d packets meanwhile", lo.TxPackets-loBefore.TxPackets)
	}
}

// movesRefused: the bed is the init of a PID namespace of its own, so its parent has no pid in it,
// and the parent's network namespace can be named neither through /proc/<pid> nor through
// IFLA_NET_NS_PID; and a user namespace has no capability over a network namespace it does not
// own, shown one level down (the bed's own shape towards the host): a role in a user namespace
// nested in the bed may neither move nor change the bed's cable end (EPERM).
func movesRefused(t *testing.T, b *netns.Bed) {
	t.Helper()
	m := b.Main()
	if pid, ppid := os.Getpid(), os.Getppid(); pid != 1 || ppid != 0 {
		t.Errorf("the bed's pid %d and parent pid %d, want 1 and 0 (the init of its own PID namespace)", pid, ppid)
	}
	parent := b.ParentPID()
	if f, err := os.Open("/proc/" + strconv.Itoa(parent) + "/ns/net"); !errors.Is(err, fs.ErrNotExist) {
		if f != nil {
			_ = f.Close()
		}
		t.Errorf("opening the network namespace of the parent's pid %d: %v, want ENOENT", parent, err)
	}
	v0 := m.Link("v0")
	if err := m.RT().Move(v0.Index, -1, parent); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("moving v0 to the network namespace of the parent's pid %d: %v, want ESRCH", parent, err)
	}
	if res := b.NestedRoot("mover"); !res.Passed() || string(res.Data) != "move=EPERM down=EPERM" {
		t.Errorf("a nested user namespace changing the bed's v0: %q (exit %d %v)\n%s", res.Data, res.ExitCode, res.Err, res.Output)
	}
	if got := m.Link("v0"); got.Index != v0.Index || !got.Up() {
		t.Errorf("v0 changed: %+v", got)
	}
}

// moverRole runs in a user namespace nested in the bed, in the bed's network namespace: it tries
// to move the bed's v0 to the bed's own namespace and to set it down, and reports both errnos.
func moverRole(t testing.TB) []byte {
	c, err := nl.Dial(unix.NETLINK_ROUTE)
	if err != nil {
		t.Fatalf("mover: %v", err)
	}
	defer func() { _ = c.Close() }()
	v0, err := c.LinkByName("v0")
	if err != nil {
		t.Fatalf("mover: %v", err)
	}
	name := func(err error) string {
		if errors.Is(err, syscall.EPERM) {
			return "EPERM"
		}
		return fmt.Sprint(err)
	}
	return []byte("move=" + name(c.Move(v0.Index, -1, 1)) + " down=" + name(c.SetUp(v0.Index, false)))
}

// 5.4.1: the marker alone is never trusted. The test process, which is not in a bed, ran the
// child's own check with the very marker it gave the bed, and was refused; and processes started
// with a bed marker but not made a bed are refused by the child's own checks where the child
// makes them, before any change: the namespace check, the ownership of the network namespace,
// the map check, and the map check after a Users child's maps were written (each case gets past
// every check but the one it proves), and, for a Users child after its second execve, the check
// that the process that released it still holds its release pipe (that case would fail the map
// check too; the parent check comes first, so its own message proves it). The same holds for a role marker: a process given one
// outside its bed refuses before the role's function runs.
func TestMarkerAloneNotTrusted(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if netns.MadeFromForgedMarker(b) {
			t.Log("a bed was made from a forged marker; the bed that started this process fails the test")
			return
		}
		f := b.ParentFindings()
		for _, want := range []string{netns.FindSameUserNS, netns.FindSameNetNS} {
			if !slices.Contains(f, want) {
				t.Errorf("the parent's own check found %v, want %s among them", f, want)
			}
		}
		const refused = "netns: refused before any change: "
		for _, c := range []struct{ kind, want string }{
			{"same-namespaces", refused + netns.FindSameUserNS + ", " + netns.FindSameNetNS + "\n"},
			{"not-owned", refused + netns.FindForeignNetNS + "\n"},
			{"other-map", refused + netns.FindUnexpectedMap + "\n"},
			{"stage-one-other-map", "netns: refused after the maps were written: " + netns.FindUnexpectedMap + "\n"},
			{"stage-two-parent-gone", "netns: refused: " + netns.FindParentGone + ": descriptor 3 has events "},
		} {
			res := b.ForgedMarkerChild(c.kind)
			out := string(res.Output)
			if res.Err != nil || res.ExitCode != 1 || !strings.Contains(out, c.want) || strings.Contains(out, "made from a forged marker") {
				t.Errorf("%s: exit %d %v, want exit 1 with %q; output:\n%s", c.kind, res.ExitCode, res.Err, c.want, out)
			}
		}
		const roleRefused = "netns: the role forged refused to run outside its bed: "
		for _, c := range []struct{ kind, want string }{
			{"same-namespaces", roleRefused + netns.FindSameUserNS + ", " + netns.FindSameNetNS + "\n"},
			{"nested-same", roleRefused + netns.FindSameUserNS + ", " + netns.FindSameNetNS + ", " + netns.FindUnexpectedMap + "\n"},
			{"other-map", roleRefused + netns.FindUnexpectedMap + "\n"},
		} {
			res := b.ForgedRoleChild(c.kind, "forged")
			out := string(res.Output)
			if res.Err != nil || res.ExitCode != 1 || !strings.Contains(out, c.want) || strings.Contains(out, "the forged role ran") || len(res.Data) != 0 {
				t.Errorf("role %s: exit %d %v data %q, want exit 1 with %q; output:\n%s", c.kind, res.ExitCode, res.Err, res.Data, c.want, out)
			}
		}
	}, netns.Role("forged", func(t testing.TB) []byte {
		t.Log("the forged role ran")
		return []byte("ran")
	}))
}

// 5.4.1 "Fail closed": in run N the test process is in the initial user namespace, and the
// child-side check, run in that process, refuses it because its uid_map is the initial map.
func TestRefusesInitialUserNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if f := b.ParentFindings(); !slices.Contains(f, netns.FindInitialMap) {
			t.Errorf("the parent's own check found %v, want %s", f, netns.FindInitialMap)
		}
	})
}

// freeTunnelName is a sample component of catalogue row 9 (brief F-06 3.1): it picks the first
// VPN link name that is not in use. The Python test assumed wg0 and tun0 absent and failed on a
// box that had them (1814fd1); in a bed the list comes from a fresh namespace, never the host's.
func freeTunnelName(links []nl.Link) string {
	used := map[string]bool{}
	for _, l := range links {
		used[l.Name] = true
	}
	for i := 0; ; i++ {
		if name := "wg" + strconv.Itoa(i); !used[name] {
			return name
		}
	}
}

// Catalogue row 9: the link list a component sees in the bed is its node's own, so its answer
// does not depend on the machine or on the other namespaces: with wg0 and wg1 made in other
// namespaces of the same bed, wg0 is free in a fresh node, and taken once the test makes it there.
func TestCatalogue09LinkListFromFreshNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		b.Cable(b.Main(), "wg0", b.Node("other"), "wg1")
		n := b.Node("vpn")
		if got := freeTunnelName(n.Links()); got != "wg0" {
			t.Fatalf("in a fresh node: %s, want wg0", got)
		}
		b.Cable(n, "wg0", b.Main(), "peer0")
		if got := freeTunnelName(n.Links()); got != "wg1" {
			t.Fatalf("with wg0 made by the test: %s, want wg1", got)
		}
	})
}

// receiveIn listens for UDP at the address in the node and reports, on the channel, how many
// datagrams arrived before n did or the test's real-time guard ended the wait.
func receiveIn(t *testing.T, n *netns.Node, at netip.AddrPort, count int) <-chan int {
	t.Helper()
	var pc net.PacketConn
	if err := n.Do(func() (err error) { pc, err = net.ListenPacket("udp", at.String()); return err }); err != nil {
		t.Fatalf("UDP at %v in %s: %v", at, n.Name(), err)
	}
	stop := context.AfterFunc(tier.RealDeadline(t, hangLimit), func() { _ = pc.Close() })
	got := make(chan int, 1)
	go func() {
		defer stop()
		defer func() { _ = pc.Close() }()
		buf := make([]byte, 1500)
		k := 0
		for k < count {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				break
			}
			k++
		}
		got <- k
	}()
	return got
}
