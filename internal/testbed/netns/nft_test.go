package netns_test

import (
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/nl"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// F-04d 4.15 †, 5.4.4: nf_tables works in a network namespace owned by the bed's user namespace:
// a table made by netlink is listed, and its rule changes what the kernel does (a connection
// that worked is reset once the rule is in).
func TestNftInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z, _ := pair(b)
		at := netip.AddrPortFrom(wan(2), 22)
		tcpServe(t, z, at)
		if err := tcpDial(t, a, at); err != nil {
			t.Fatalf("before the rule: %v", err)
		}
		b.Nft(z, nl.NftTable{Family: unix.NFPROTO_INET, Name: "nmb-test", Chains: []nl.NftChain{{
			Name: "input", Hook: unix.NF_INET_LOCAL_IN, Policy: nl.VerdictAccept,
			Rules: []nl.NftRule{{L4Proto: unix.IPPROTO_TCP, DPort: 22, Reject: true}},
		}}})
		if names := b.NftTables(z, unix.NFPROTO_INET); !slices.Contains(names, "nmb-test") {
			t.Fatalf("tables %v", names)
		}
		if err := tcpDial(t, a, at); !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("with the rule: %v, want ECONNREFUSED (a reset)", err)
		}
	})
}

// sampleRules reads the made-up rule set of the test data.
func sampleRules(t *testing.T) nl.NftTable {
	t.Helper()
	data, err := os.ReadFile("testdata/firewall-sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Table, Chain, Policy string
		Rules                []struct {
			Iif, Proto, Verdict string
			DPort               uint16
		}
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	protos := map[string]uint8{"tcp": unix.IPPROTO_TCP, "udp": unix.IPPROTO_UDP, "icmp": unix.IPPROTO_ICMP}
	verdicts := map[string]uint32{"accept": nl.VerdictAccept, "drop": nl.VerdictDrop}
	c := nl.NftChain{Name: f.Chain, Hook: unix.NF_INET_LOCAL_IN, Policy: verdicts[f.Policy]}
	for _, r := range f.Rules {
		c.Rules = append(c.Rules, nl.NftRule{IifName: r.Iif, L4Proto: protos[r.Proto], DPort: r.DPort,
			Verdict: verdicts[r.Verdict], Reject: r.Verdict == "reject"})
	}
	return nl.NftTable{Family: unix.NFPROTO_INET, Name: f.Table, Chains: []nl.NftChain{c}}
}

// REQ-RM-1464 (F-06's part), REQ-CL-0212: the RouterBox topology carries N-02's pass criteria. With
// a sample rule set on the box, the LAN client reaches TCP 22 and UDP 53, the internet node does
// not, and the internet node's ping and a UDP "VPN" port do.
func TestFirewallCriteriaExpressible(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		r := netns.RouterBox(b, 1)
		lan, wanAddr := r.BoxAddr, r.BoxWAN
		tcpServe(t, r.Box, netip.AddrPortFrom(lan, 22))
		tcpServe(t, r.Box, netip.AddrPortFrom(wanAddr, 22))
		udpEcho(t, r.Box, netip.AddrPortFrom(lan, 53))
		udpEcho(t, r.Box, netip.AddrPortFrom(wanAddr, 53))
		udpEcho(t, r.Box, netip.AddrPortFrom(wanAddr, 51820))
		b.Nft(r.Box, sampleRules(t))
		client := r.Clients[0]
		check := func(what string, err, want error) {
			t.Helper()
			if (want == nil && err != nil) || (want != nil && !errors.Is(err, want)) {
				t.Errorf("%s: %v, want %v", what, err, want)
			}
		}
		check("LAN client to TCP 22", tcpDial(t, client, netip.AddrPortFrom(lan, 22)), nil)
		check("LAN client to UDP 53", udpAsk(t, client, netip.AddrPortFrom(lan, 53)), nil)
		check("internet to TCP 22", tcpDial(t, r.Internet, netip.AddrPortFrom(wanAddr, 22)), syscall.ECONNREFUSED)
		check("internet to UDP 53", udpAsk(t, r.Internet, netip.AddrPortFrom(wanAddr, 53)), syscall.ECONNREFUSED)
		check("internet to the VPN port", udpAsk(t, r.Internet, netip.AddrPortFrom(wanAddr, 51820)), nil)
		if got, err := r.Internet.Ping(tier.RealDeadline(t, hangLimit), wanAddr, 2); err != nil || got != 2 {
			t.Errorf("internet ping to the box: %d replies, %v", got, err)
		}
		if !reserved.IsReserved(lan) || !reserved.IsReserved(wanAddr) {
			t.Errorf("addresses %v %v", lan, wanAddr)
		}
	})
}
