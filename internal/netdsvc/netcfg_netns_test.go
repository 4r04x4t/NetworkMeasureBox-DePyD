//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/netd/firewall"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/tune"
)

// On a real kernel: in router mode a settings change moves the LAN address at once, and the
// address comes back when the change is not confirmed in time.
func TestNetSetInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		r := newLANRig(t, b)
		defer r.close()
		be, w, sys, ctx, ctl, clk, k := r.be, r.w, r.sys, r.ctx, r.ctl, r.clk, r.k
		dir, rootDir := t.TempDir(), t.TempDir()
		if err := os.Chmod(rootDir, 0o700); err != nil { // #nosec G302 -- a folder: owner only
			t.Fatal(err)
		}
		mc := NewModeCtl(ctl, k, be, mode.FileStore{Path: dir + "/pending.json"}, dir+"/mode.json", func() int64 { return 1 }, nil).
			WithNet(speedconf.Source{Folder: rootDir, Owner: uint32(os.Getuid())}, dir+"/network.json", dir+"/network.pending.json") // #nosec G115 -- a uid
		mc.WithLAN(mc.net.lanPlan)
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow, Firewall: ctl, Mode: mc}
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		if a := mc.Call(ctx, ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "lan0", WAN: "v0", ChangeID: "m1"}); !a.Applied {
			t.Fatalf("router: %+v", a)
		}
		if a := mc.Call(ctx, ModeRequest{Op: OpModeConfirm, ChangeID: "m1"}); !a.Applied {
			t.Fatalf("confirm: %+v", a)
		}
		def := netip.MustParsePrefix("192.168.100.1/24") // the schema's default gateway_ip
		moved := netip.MustParsePrefix("192.168.101.1/24")
		if !hasAddr(t, ctx, be, def) {
			t.Fatal("no default LAN address")
		}
		a1 := mc.NetCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "n1",
			Values: map[string]string{"gateway_ip": "192.168.101.1", "dhcp_range_start": "192.168.101.100", "dhcp_range_end": "192.168.101.200"}})
		if !a1.Applied || !hasAddr(t, ctx, be, moved) || hasAddr(t, ctx, be, def) {
			t.Fatalf("set: %+v", a1)
		}
		clk.Advance(301 * time.Second)
		for !hasAddr(t, ctx, be, def) || hasAddr(t, ctx, be, moved) {
			select {
			case <-ctx.Done():
				t.Fatal("the LAN address did not come back")
			default:
				runtime.Gosched()
			}
		}
		if g := mc.NetCall(ctx, NetRequest{Op: OpNetGet}); g.Pending != "" || g.Values["gateway_ip"] != "" {
			t.Fatalf("after the revert: %+v", g)
		}
	})
}

// lanRig is box a with lan0 cabled to the client c, the owner's session held, the firewall
// controller in a's namespace and the kernel tee the loop steps on.
type lanRig struct {
	a     *netns.Node
	be    *rtnl.Backend
	w     *rtnl.Watcher
	sys   *tune.Sysctl
	ctx   context.Context
	ctl   *firewall.Controller
	clk   *clock.FakeClock
	k     *tee
	lanGW netip.Addr
	done  []func()
}

// close releases the rig in reverse order; call it with defer inside the bed.
func (r *lanRig) close() {
	for i := len(r.done) - 1; i >= 0; i-- {
		r.done[i]()
	}
}

// newLANRig builds the rig; the caller defers its close.
func newLANRig(t *testing.T, b *netns.Bed) *lanRig {
	t.Helper()
	r := &lanRig{lanGW: reserved.IPv4(reserved.BlockISP, 1)}
	r.a, r.be, r.w, r.sys = open3(t, b)
	r.done = append(r.done, func() { _ = r.be.Close(); _ = r.sys.Close() })
	c := b.Node("c")
	b.Cable(r.a, "lan0", c, "c0")
	b.Addr(r.a, "lan0", netip.PrefixFrom(r.lanGW, 24))
	b.Addr(c, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
	owner := ownerSession(t, r.a, c, r.lanGW)
	r.done = append(r.done, func() { _ = owner.Close() })
	ctx, stop := context.WithCancel(tier.RealDeadline(t, 30*time.Second))
	r.done = append(r.done, stop)
	r.ctx = ctx
	fw, fwdf := openFw(t, r.a)
	r.ctl = &firewall.Controller{Backend: fw, Forward: nsFwd{r.a, fwdf}, Conns: nsConns(r.a), Enforce: func() (bool, string) { return false, "off" }}
	r.clk = clock.New(time.Unix(1700000000, 0), time.UTC)
	r.k = &tee{Backend: r.be, Watcher: r.w, loop: make(chan struct{})}
	return r
}
