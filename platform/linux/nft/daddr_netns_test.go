package nft

import (
	"net/netip"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// A daddr prefix match (N-14b) verifies equal in both families and drops only its network.
func TestDaddrActsInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := pair(b)
		ctx := tier.RealDeadline(t, 20*time.Second)
		serve(t, z, 80)
		other := netip.PrefixFrom(wan(1), 32) // the box's own address: never a destination here
		tbl := Table{Name: "nmb_daddr", Comment: "nmb:n-14b", Chains: []Chain{{Name: "output", Type: TypeFilter,
			Hook: HookOutput, Priority: PrioFilter, Rules: []Rule{
				{Match: []Match{{Kind: Daddr, Net: other}}, Stmt: Drop},
				{Match: []Match{{Kind: Daddr, Net: netip.MustParsePrefix("fc00::/7")}}, Stmt: Drop},
				{Match: []Match{{Kind: Daddr, Neg: true, Net: netip.MustParsePrefix("fe80::/10")}, {Kind: L4Proto, U8: 58}}, Stmt: Accept}}}}}
		withConn(t, a, func(c *Conn) error { return applyTwice(ctx, c, tbl) })
		if err := dial(ctx, a, netip.AddrPortFrom(wan(2), 80)); err != nil {
			t.Fatalf("a /32 of another address dropped: %v", err)
		}
		tbl.Chains[0].Rules[0].Match[0].Net = netip.PrefixFrom(wan(2), 30).Masked()
		withConn(t, a, func(c *Conn) error { return applyTwice(ctx, c, tbl) })
		if err := dial(ctx, a, netip.AddrPortFrom(wan(2), 80)); err == nil {
			t.Fatal("the /30 holding z is not dropped")
		}
	})
}

func TestDaddrText(t *testing.T) {
	m := Match{Kind: Daddr, Neg: true, Net: netip.MustParsePrefix("10.1.2.3/8")}
	if got := matchText(m); got != "ip daddr != 10.0.0.0/8" {
		t.Fatal(got)
	}
	if validRule(Rule{Match: []Match{{Kind: Daddr}}, Stmt: Drop}) == nil {
		t.Fatal("an empty prefix accepted")
	}
}
