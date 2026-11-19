package netns_test

import (
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

func isp(n int) netip.Addr { return reserved.IPv4(reserved.BlockISP, n) }

// 5.4.2, 5.4.3: a bridge with VLAN filtering on reports it back, and with every port in the
// kernel's default VLAN 1 it still forwards between its ports.
func TestVLANFilteringBridge(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		sw, c1, c2 := b.Node("sw"), b.Node("c1"), b.Node("c2")
		b.Cable(c1, "eth0", sw, "p1")
		b.Cable(c2, "eth0", sw, "p2")
		b.VLANBridge(sw, "br0", "p1", "p2")
		if br := sw.Link("br0"); br.Kind != "bridge" || !br.Info.VlanFiltering {
			t.Fatalf("br0: kind %q, VLAN filtering %v", br.Kind, br.Info.VlanFiltering)
		}
		b.Addr(c1, "eth0", wan24(11))
		b.Addr(c2, "eth0", wan24(12))
		pings(t, c1, wan(12))
	})
}

// 5.4.3: an 802.1Q VLAN link on each end of a cable carries the traffic of its own subnet (an
// id that did not match would leave the far end silent); its parent and id read back.
func TestVLANLinkCarriesItsSubnet(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z, _ := pair(b)
		b.VLAN(a, "v0", "vl7", 7)
		b.VLAN(z, "v1", "vl7", 7)
		b.Addr(a, "vl7", netip.PrefixFrom(isp(1), 24))
		b.Addr(z, "vl7", netip.PrefixFrom(isp(2), 24))
		before := b.Counters(a, "vl7")
		pings(t, a, isp(2))
		l := a.Link("vl7")
		if l.Kind != "vlan" || l.Info.VlanID != 7 || l.Parent != a.Link("v0").Index {
			t.Errorf("vl7: kind %q id %d parent %d, want vlan 7 on v0 (%d)", l.Kind, l.Info.VlanID, l.Parent, a.Link("v0").Index)
		}
		if sent := l.Stats.TxPackets - before.TxPackets; sent < 2 {
			t.Errorf("vl7 sent %d packets, want the 2 echo requests", sent)
		}
	})
}

// 5.4.3: a macvlan in bridge mode on a cable end answers at its own MAC address (the node's
// arp_ignore 1 keeps the parent from answering for it, so the echo requests arrive on mv0 and not
// on v1), and reads back its parent and mode; a
// dummy link is made and up.
func TestMacvlanAndDummyLinks(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		b.Cable(a, "v0", z, "v1")
		b.Addr(a, "v0", wan24(1))
		z.Sysctl("net/ipv4/conf/all/arp_ignore", "1")
		b.Macvlan(z, "v1", "mv0", nl.MacvlanBridge)
		b.Addr(z, "mv0", wan24(3))
		before := b.Counters(z, "mv0")
		pings(t, a, wan(3))
		l := z.Link("mv0")
		if l.Kind != "macvlan" || l.Info.MacvlanMode != nl.MacvlanBridge || l.Parent != z.Link("v1").Index {
			t.Errorf("mv0: kind %q mode %d parent %d", l.Kind, l.Info.MacvlanMode, l.Parent)
		}
		// Only the echo requests are counted: they reach mv0 only if a resolved wan(3) to mv0's own MAC.
		// The broadcast ARP request is counted by the macvlan's work queue after it was handed on
		// (macvlan_broadcast), so the reply can come back before that count (seen once in 40 runs).
		if got := l.Stats.RxPackets - before.RxPackets; got < 2 {
			t.Errorf("mv0 received %d packets, want the 2 echo requests sent to its own MAC address", got)
		}
		if !reserved.IsReservedMAC(l.MAC.String()) {
			t.Errorf("mv0 MAC %s is not a reserved test address", l.MAC)
		}
		b.Dummy(a, "dum0")
		if d := a.Link("dum0"); d.Kind != "dummy" || !d.Up() {
			t.Errorf("dum0: kind %q up %v", d.Kind, d.Up())
		}
	})
}

// 5.4.2: netem's loss and duplication reach the kernel, not only the delay: with 100 % loss on
// a's side nothing crosses the cable; with 100 % duplication every datagram arrives twice; and
// the kernel takes the whole set of impairments at once.
func TestImpairLossDuplicationAndTheWholeSet(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, _, c := pair(b)
		b.Impair(a, "v0", nl.Netem{LossPct: 100})
		w := b.Watch(c)
		sendUDP(t, a, wan(1), netip.AddrPortFrom(wan(2), 9), 5, 100)
		netns.AssertNoTrafficOn(t, w, c)
		k, m := b.Node("k"), b.Node("m")
		b.Cable(k, "v0", m, "v1")
		b.Addr(k, "v0", netip.PrefixFrom(isp(1), 24))
		b.Addr(m, "v1", netip.PrefixFrom(isp(2), 24))
		b.Impair(k, "v0", nl.Netem{DuplicatePct: 100})
		to := netip.AddrPortFrom(isp(2), 9)
		got := receiveIn(t, m, to, 6)
		sendUDP(t, k, isp(1), to, 3, 100)
		if n := <-got; n != 6 {
			t.Errorf("3 datagrams with 100 %% duplication: %d arrived, want 6", n)
		}
		x, y := b.Node("x"), b.Node("y")
		b.Cable(x, "v0", y, "v1")
		b.Impair(x, "v0", nl.Netem{Delay: 10 * time.Millisecond, Jitter: 5 * time.Millisecond, LossPct: 1,
			DuplicatePct: 1, ReorderPct: 25, RateBytes: 1 << 20, Limit: 500})
	})
}

// 5.4.7: a process that a program in the bed leaves in the background (a daemon's fork and
// exit) becomes the bed's child, not init's, and the bed ends it: here /bin/sh starts a second
// shell that stops itself and exits, and the bed's own clean-up (as at its end) kills and reaps it.
// A bed that ends with such a process left fails its test: a bed nested in a role (its parent is
// uid 0 of the role's namespace) leaves one, and the role sees that bed's test fail with the list.
func TestNoProcessOutlivesTheBed(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		if netns.ParentWasRoot(b) {
			detach(t, b)
			return // the bed ends with the stopped shell left
		}
		res := b.NestedRoot("nest")
		if out := string(res.Data); !res.Passed() || !strings.HasPrefix(out, "skipped=false failed=true") ||
			!strings.Contains(out, "processes were still running when the bed ended and were killed") {
			t.Errorf("a nested bed that left a process: %s\n%s", out, res.Output)
		}
		pid := detach(t, b)
		ended, err := b.EndLeftovers()
		if err != nil || len(ended) != 1 || ended[0] != pid {
			t.Fatalf("the bed ended %v (%v), want [%d]", ended, err, pid)
		}
		if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("process %d is still there: %v", pid, err)
		}
	}, netns.Role("nest", func(t testing.TB) []byte {
		rec := host.NewRecorder(t)
		rec.Run(func(tb testing.TB) { netns.StartPath(tb, 0) })
		return roleOutcome(rec)
	}))
}

// detach starts a shell in the bed that leaves a stopped shell behind and exits; it returns the
// stopped shell's pid, after checking that the bed's process adopted it.
func detach(t *testing.T, b *netns.Bed) int {
	t.Helper()
	res := b.Main().Exec("/bin/sh", "-c", `/bin/sh -c 'kill -STOP $$' </dev/null >/dev/null 2>&1 & echo $!`)
	pid, err := strconv.Atoi(strings.TrimSpace(string(res.Output)))
	if !res.Passed() || err != nil {
		t.Fatalf("starting the background shell: exit %d %v, output %q", res.ExitCode, res.Err, res.Output)
	}
	if ppid := statPPID(t, pid); ppid != os.Getpid() {
		t.Fatalf("the detached shell %d has the parent %d, want the bed's process %d", pid, ppid, os.Getpid())
	}
	return pid
}

// statPPID reads the parent of a process from /proc/<pid>/stat (the field after the state).
func statPPID(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	ppid, err := strconv.Atoi(f[1])
	if err != nil {
		t.Fatalf("/proc/%d/stat %q", pid, s)
	}
	return ppid
}
