package nft

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/flood"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// floodTable: an echo limit before the conntrack accept (one echo id is established after its
// first reply), a per-source SYN meter, a global SYN cap, a per-source connection
// count on port 80, all counted; port 80 open, the rest dropped.
func floodTable() Table {
	tcp := Match{Kind: L4Proto, U8: unix.IPPROTO_TCP}
	return Table{Name: "nmb_flood", Comment: "nmb:test", Sets: []Set{{Name: "syn4", Timeout: 60}, {Name: "syn6", V6: true, Timeout: 60},
		{Name: "conn4"}},
		Chains: []Chain{{Name: "input", Type: TypeFilter, Hook: HookInput, Priority: -5, Rules: []Rule{
			{Match: []Match{{Kind: CtState, U32: StateInvalid}}, Stmt: Drop, Counter: "invalid"},
			{Match: []Match{{Kind: ICMPType, U8: 8}, {Kind: LimitOver, U32: 10, U16: 20}}, Stmt: Drop, Counter: "echo"},
			{Match: []Match{{Kind: CtState, U32: StateEstablished | StateRelated}}, Stmt: Accept},
			{Match: []Match{{Kind: TCPSyn}, {Kind: CtState, U32: StateNew}, {Kind: MeterOver, Name: "syn4", U8: 4, U32: 20, U16: 40}}, Stmt: Drop, Counter: "syn_src"},
			{Match: []Match{{Kind: TCPSyn}, {Kind: CtState, U32: StateNew}, {Kind: MeterOver, Name: "syn6", U8: 6, U32: 20, U16: 40}}, Stmt: Drop, Counter: "syn_src"},
			{Match: []Match{{Kind: TCPSyn}, {Kind: CtState, U32: StateNew}, {Kind: LimitOver, U32: 500, U16: 1000}}, Stmt: Drop, Counter: "syn_all"},
			{Match: []Match{{Kind: ICMPType, U8: 8}}, Stmt: Accept},
			{Match: []Match{tcp, {Kind: DPort, U16: 80}, {Kind: CtState, U32: StateNew}, {Kind: ConnOver, Name: "conn4", U8: 4, U32: 50}}, Stmt: Drop, Counter: "conn_src"},
			{Match: []Match{tcp, {Kind: DPort, U16: 80}}, Stmt: Accept},
			{Stmt: Drop, Counter: "closed"}}}}}
}

// SEC-FLOOD: the meters load and verify equal; a SYN flood and an echo flood are cut by their
// rules and counted; a normal connection still works during it.
func TestFloodMetersInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := pair(b)
		ctx := tier.RealDeadline(t, 30*time.Second)
		serve(t, a, 80)
		withConn(t, a, func(c *Conn) error { return applyTwice(ctx, c, floodTable()) })
		err := z.Do(func() error {
			if n, err := flood.SYN(wan(2), netip.AddrPortFrom(wan(1), 81), 3000); err != nil || n == 0 {
				return fmt.Errorf("syn flood: %d %v", n, err)
			}
			time.Sleep(200 * time.Millisecond)
			if n, err := flood.Echo(wan(1), 500); err != nil || n == 0 {
				return fmt.Errorf("echo flood: %d %v", n, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second) // the per-source bucket refills: a normal connection is served
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 80)); err != nil {
			t.Errorf("port 80 after the flood: %v", err)
		}
		withConn(t, a, func(c *Conn) error {
			got, err := c.Counters(ctx, "nmb_flood")
			if err != nil {
				return err
			}
			if got["syn_src"].Packets < 2000 || got["echo"].Packets < 300 {
				return fmt.Errorf("counters %+v", got)
			}
			if _, ok := got["closed"]; !ok {
				return fmt.Errorf("no closed counter: %+v", got)
			}
			return nil
		})
	})
}
