//go:build !router

package netdsvc

import (
	"context"
	"net"
	"net/netip"
	"runtime"
	"testing"
	"time"

	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
	"nmb/platform/linux/tune"
)

// inNode runs the namespace-bound parts (a fresh netlink socket, a /proc/sys open) on the box.
type nsFwd struct {
	n *netns.Node
	f *nft.Forwarding
}

func (x nsFwd) Set(key string, on bool) error {
	return x.n.Do(func() error { return x.f.Set(key, on) })
}

func (x nsFwd) get() bool {
	var on bool
	_ = x.n.Do(func() (err error) { on, err = x.f.Get(nft.FwdIPv4); return err })
	return on
}

// T-N03-30 on a real kernel: the loop takes the owner's router switch over its verb, builds
// nmb_nat and forwarding, and undoes both when the change is not confirmed in time.
func TestModeLoopInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be, w, sys := open3(t, b)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		c := b.Node("c")
		b.Cable(a, "lan0", c, "c0")
		lanGW := reserved.IPv4(reserved.BlockISP, 1)
		b.Addr(a, "lan0", netip.PrefixFrom(lanGW, 24))
		b.Addr(c, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
		owner := ownerSession(t, a, c, lanGW)
		defer func() { _ = owner.Close() }()
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 30*time.Second))
		defer stop()
		fw, fwdf := openFw(t, a)
		f := nsFwd{a, fwdf}
		conns := func(ctx context.Context, p []uint16) (out []sockdiag.Conn, err error) {
			err = a.Do(func() (e error) { out, e = sockdiag.Established(ctx, p); return e })
			return out, err
		}
		ctl := &firewall.Controller{Backend: fw, Forward: f, Conns: conns, Enforce: func() (bool, string) { return false, "off" }}
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{})}
		dir := t.TempDir()
		lanAddr := netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 5), 24)
		mc := NewModeCtl(ctl, k, be, mode.FileStore{Path: dir + "/pending.json"}, dir+"/mode.json", func() int64 { return 1 }, nil).
			WithLAN(func() (lan.Config, error) { return lan.Config{Addr: lanAddr}, nil })
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow, Firewall: ctl, Mode: mc}
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		r := ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "lan0", WAN: "v0", ChangeID: "t1", DeadlineS: 60}
		if a := mc.Call(ctx, r); !a.Applied {
			t.Fatalf("set: %+v (firewall %+v)", a, l.Status().Firewall)
		}
		if !f.get() || !hasAddr(t, ctx, be, lanAddr) {
			t.Fatal("forwarding off or no LAN address in router mode")
		}
		clk.Advance(61 * time.Second)
		waitMode(t, ctx, l, link.ModeStandalone)
		if hasAddr(t, ctx, be, lanAddr) {
			t.Fatal("the LAN address stayed after the revert")
		}
		if f.get() {
			t.Fatalf("forwarding stayed on after the revert: %+v %+v", l.Status().Firewall, l.Status().Mode)
		}
	})
}

// ownerSession is the owner's SSH-port connection from c to the box's LAN address.
func ownerSession(t *testing.T, a, c *netns.Node, at netip.Addr) net.Conn {
	t.Helper()
	var l net.Listener
	if err := a.Do(func() (err error) { l, err = net.Listen("tcp", netip.AddrPortFrom(at, 22).String()); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for x, err := l.Accept(); err == nil; x, err = l.Accept() {
			t.Cleanup(func() { _ = x.Close() })
		}
	}()
	var s net.Conn
	if err := c.Do(func() (err error) { s, err = net.Dial("tcp", netip.AddrPortFrom(at, 22).String()); return err }); err != nil {
		t.Fatal(err)
	}
	return s
}

func waitMode(t *testing.T, ctx context.Context, l *Loop, want string) {
	t.Helper()
	for {
		if st := l.Status(); st.Mode != nil && st.Mode.Active == want && st.Mode.Pending == nil && st.Mode.Last != nil && st.Mode.Last.Reason == mode.ReasonRevert {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("mode never became %s: %+v", want, l.Status().Mode)
		default:
			runtime.Gosched()
		}
	}
}

// openFw opens nf_tables and the forwarding keys in node a.
func openFw(t *testing.T, a *netns.Node) (*nft.Conn, *nft.Forwarding) {
	t.Helper()
	var fw *nft.Conn
	var fwdf *nft.Forwarding
	if err := a.Do(func() (err error) {
		if fw, err = nft.Open(); err != nil {
			return err
		}
		fwdf, err = nft.OpenForwarding(tune.ProcSys)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fw.Close() })
	return fw, fwdf
}

// hasAddr: the address is on a link of the box, marked as NMB's.
func hasAddr(t *testing.T, ctx context.Context, be *rtnl.Backend, p netip.Prefix) bool {
	t.Helper()
	s, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s.Addrs {
		if a.Prefix == p && a.Proto == rtnl.ProtoNMB {
			return true
		}
	}
	return false
}
