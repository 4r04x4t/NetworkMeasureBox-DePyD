package nft

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	pnl "nmb/platform/linux/nl"
)

func messageOf(b []byte) pnl.Message { return pnl.Message{Data: b} }

func wan(n int) netip.Addr { return reserved.IPv4(reserved.BlockBoxWAN, n) }

func pair(b *netns.Bed) (*netns.Node, *netns.Node) {
	a, z := b.Node("a"), b.Node("z")
	b.Cable(a, "v0", z, "v1")
	b.Addr(a, "v0", netip.PrefixFrom(wan(1), 24))
	b.Addr(z, "v1", netip.PrefixFrom(wan(2), 24))
	return a, z
}

// withConn runs fn with a backend socket opened in node n.
func withConn(t *testing.T, n *netns.Node, fn func(c *Conn) error) {
	t.Helper()
	err := n.Do(func() error {
		c, err := Open()
		if err != nil {
			return err
		}
		defer func() { _ = c.Close() }()
		return fn(c)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// dial connects with a short bound: a dropped SYN is the expected outcome of a closed port.
func dial(ctx context.Context, n *netns.Node, at netip.AddrPort) error {
	return n.Do(func() error {
		d := net.Dialer{Timeout: time.Second}
		c, err := d.DialContext(ctx, "tcp", at.String())
		if err == nil {
			_ = c.Close()
		}
		return err
	})
}

func applyTwice(ctx context.Context, c *Conn, t Table) error {
	for i := 0; i < 2; i++ {
		if err := c.Apply(ctx, []Table{t}); err != nil {
			return fmt.Errorf("apply %d: %w", i, err)
		}
		if d, err := c.Verify(ctx, t); d != "" || err != nil {
			return fmt.Errorf("verify %d: %q %v", i, d, err)
		}
	}
	return nil
}

// T-IDEM-1, T-FOREIGN-1: every model form loads and verifies equal; applying again changes
// nothing; a foreign table stays; Remove takes only NMB's table.
func TestApplyVerifyInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, _ := pair(b)
		ctx := tier.RealDeadline(t, 20*time.Second)
		withConn(t, a, func(c *Conn) error {
			if err := foreign(ctx, c); err != nil {
				return err
			}
			if err := applyTwice(ctx, c, sample()); err != nil {
				return err
			}
			changed := sample()
			changed.Chains[0].Rules = changed.Chains[0].Rules[1:]
			if d, _ := c.Verify(ctx, changed); d == "" {
				return errors.New("a different model verified equal")
			}
			if err := c.Remove(ctx, []string{"nmb_test", "nmb_never"}); err != nil {
				return err
			}
			names, err := c.Tables(ctx)
			if err != nil || !slices.Equal(names, []string{"foreign"}) {
				return fmt.Errorf("tables %v %v", names, err)
			}
			if d, _ := c.Verify(ctx, sample()); d != "missing" {
				return fmt.Errorf("removed table: %q", d)
			}
			if c.Remove(ctx, []string{"foreign"}) == nil {
				return errors.New("a foreign table could be removed")
			}
			return nil
		})
	})
}

// serve accepts on the ports of node n until the test ends.
func serve(t *testing.T, n *netns.Node, ports ...uint16) {
	t.Helper()
	for _, p := range ports {
		var l net.Listener
		err := n.Do(func() (err error) {
			l, err = net.Listen("tcp", netip.AddrPortFrom(wan(1), p).String())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for c, err := l.Accept(); err == nil; c, err = l.Accept() {
				_ = c.Close()
			}
		}()
	}
}

func guard() Table {
	return Table{Name: "nmb_host", Comment: "nmb:n-02", Chains: []Chain{{Name: "input", Type: TypeFilter,
		Hook: HookInput, Priority: -5, Rules: []Rule{
			{Match: []Match{{Kind: Iif, Name: "lo"}}, Stmt: Accept},
			{Match: []Match{{Kind: CtState, U32: StateEstablished | StateRelated}}, Stmt: Accept},
			{Match: []Match{{Kind: L4Proto, U8: 6}, {Kind: DPort, U16: 80}}, Stmt: Accept},
			{Stmt: Drop}}}}}
}

// The rules act: a closed port is closed, an open one open, and a refused batch changes
// nothing (atomic, N02-R05).
func TestRulesActInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := pair(b)
		ctx := tier.RealDeadline(t, 20*time.Second)
		serve(t, a, 22, 80)
		withConn(t, a, func(c *Conn) error {
			if err := c.Apply(ctx, []Table{guard()}); err != nil {
				return err
			}
			bad := Table{Name: "nmb_bad", Chains: []Chain{{Name: "x", Type: TypeNAT, Hook: HookForward}}} // nat has no forward hook
			if c.Apply(ctx, []Table{guard(), bad}) == nil {
				return errors.New("a batch with a bad chain applied")
			}
			if names, _ := c.Tables(ctx); slices.Contains(names, "nmb_bad") {
				return errors.New("half a batch applied")
			}
			return nil
		})
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 22)); err == nil {
			t.Error("port 22 open behind the guard")
		}
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 80)); err != nil {
			t.Errorf("port 80: %v", err)
		}
	})
}

// foreign makes the table "foreign" the way another program would (the backend itself refuses
// any name without the nmb_ prefix).
func foreign(ctx context.Context, c *Conn) error {
	b, err := pnl.NewBuilder(c.enc.order).Raw(nfgen(unix.NFPROTO_INET, 0)).String(unix.NFTA_TABLE_NAME, "foreign").Done()
	if err != nil {
		return err
	}
	msgs := []pnl.Message{{Header: pnl.Header{Type: msgType(unix.NFT_MSG_NEWTABLE), Flags: pnl.FlagCreate}, Data: b}}
	ch, err := c.enc.chainMessages("foreign", Chain{Name: "input", Type: TypeFilter, Hook: HookInput})
	if err != nil {
		return err
	}
	return c.batch(ctx, "test foreign table", append(msgs, ch...))
}

// A DNAT rule acts: a connection to the outside port reaches the inside one; another port of
// the same table does not move.
func TestDNATActsInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := pair(b)
		ctx := tier.RealDeadline(t, 20*time.Second)
		serve(t, a, 80)
		tbl := Table{Name: "nmb_fwd", Comment: "nmb:gaps", Chains: []Chain{{Name: "prerouting", Type: TypeNAT,
			Hook: HookPrerouting, Priority: PrioDstNAT, Rules: []Rule{forwardRule(6, 8080, wan(1).As4(), 80)}}}}
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 8080)); err == nil {
			t.Fatal("8080 open before the rule")
		}
		withConn(t, a, func(c *Conn) error { return applyTwice(ctx, c, tbl) })
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 8080)); err != nil {
			t.Errorf("8080 through dnat: %v", err)
		}
		if err := dial(ctx, z, netip.AddrPortFrom(wan(1), 8081)); err == nil {
			t.Error("8081 open")
		}
	})
}
