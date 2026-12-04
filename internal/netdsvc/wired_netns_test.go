//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
)

// snapKernel reads the kernel at each Current (the verbs' view, no watcher needed).
type snapKernel struct {
	*rtnl.Backend
	ctx context.Context
}

func (k snapKernel) Current() *rtnl.Snapshot  { s, _ := k.Snapshot(k.ctx); return s }
func (k snapKernel) Notices() <-chan struct{} { return nil }

// NETGAPS 2 on a real kernel namespace: net.wired adds NMB's default route of metric 50 via the
// cable's foreign gateway, the foreign route stays, a second call adds nothing, and net.ports
// shows the carrier going with the cable.
func TestWiredPriorityInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, z := b.Node("a"), b.Node("z")
		cable := b.Cable(a, "v0", z, "v1")
		b.Addr(a, "v0", netip.PrefixFrom(wan(1), 24))
		var be *rtnl.Backend
		if err := a.Do(func() (err error) { be, err = rtnl.Open(); return err }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = be.Close() }()
		ctx := tier.RealDeadline(t, 20*time.Second)
		b.RouteMetric(a, netip.MustParsePrefix("0.0.0.0/0"), wan(2), 100)
		m, _ := netBed(t, "")
		m.ap.k = snapKernel{Backend: be, ctx: ctx}
		m.portNames = func(*rtnl.Snapshot) []string { return []string{"v0"} } // veth ends are virtual to wiredPorts
		now := nmbclock.New(nil, nil).Mono()
		if r := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); !r.Applied || len(r.Wired) != 1 || r.Wired[0] != "v0" {
			t.Fatalf("wired: %+v", r)
		}
		own, foreign := defaults(t, ctx, be)
		if own != 50 || foreign != 100 {
			t.Fatalf("own metric %d, foreign metric %d", own, foreign)
		}
		if r := m.netCall(ctx, NetRequest{Op: OpNetWired}, now); !r.Applied || len(r.Wired) != 0 {
			t.Fatalf("again: %+v", r)
		}
		if p := m.netCall(ctx, NetRequest{Op: OpNetPorts}, now).Ports; len(p) != 1 || !p[0].Carrier || !p[0].Priority {
			t.Fatalf("ports %+v", p)
		}
		b.Pull(cable)
		if p := m.netCall(ctx, NetRequest{Op: OpNetPorts}, now).Ports; len(p) != 1 || p[0].Carrier || p[0].Speed != nil {
			t.Fatalf("pulled: %+v", p)
		}
	})
}

// defaults are the metrics of the own and the foreign IPv4 default route (0: none).
func defaults(t *testing.T, ctx context.Context, be *rtnl.Backend) (own, foreign uint32) {
	t.Helper()
	s, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Routes {
		if r.Table == rtnl.TableMain && r.Default() && r.Dst.Addr().Is4() {
			if r.Owned() {
				own = r.Metric
			} else {
				foreign = r.Metric
			}
		}
	}
	return own, foreign
}
