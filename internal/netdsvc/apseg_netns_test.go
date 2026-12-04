//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/tune"
)

// On a real kernel: router mode with an access point gives its link the /24 next to the LAN's, a
// DHCP service of its own and the LAN's trust in the firewall; the revert removes all three.
func TestAPSegmentInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, be, w, sys := open3(t, b)
		defer func() { _ = be.Close(); _ = sys.Close() }()
		c, wc := b.Node("c"), b.Node("w")
		b.Cable(a, "lan0", c, "c0")
		b.Cable(a, "wl0", wc, "w0") // stands for the access point's interface
		lanGW := reserved.IPv4(reserved.BlockISP, 1)
		b.Addr(a, "lan0", netip.PrefixFrom(lanGW, 24))
		b.Addr(c, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 2), 24))
		owner := ownerSession(t, a, c, lanGW)
		defer func() { _ = owner.Close() }()
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 30*time.Second))
		defer stop()
		fw, fwdf := openFw(t, a)
		ctl := &firewall.Controller{Backend: fw, Forward: nsFwd{a, fwdf}, Conns: nsConns(a), Enforce: func() (bool, string) { return false, "off" }}
		clk := clock.New(time.Unix(1700000000, 0), time.UTC)
		k := &tee{Backend: be, Watcher: w, loop: make(chan struct{})}
		dir := t.TempDir()
		var mu sync.Mutex
		var served []dhcpd.Plan
		lanAddr := netip.PrefixFrom(lanGW, 24)
		mc := NewModeCtl(ctl, k, be, mode.FileStore{Path: dir + "/pending.json"}, dir+"/mode.json", func() int64 { return 1 }, nil).
			WithLAN(func() (lan.Config, error) { return lan.Config{Addr: lanAddr, Lease: time.Hour}, nil }).
			WithAP(func() string { return "wl0" }, func(link string, _ [6]byte, p dhcpd.Plan) DHCPServer {
				mu.Lock()
				served = append(served, p)
				mu.Unlock()
				return &fakeDHCP{link: link, plan: p, running: make(chan struct{})}
			}).
			WithLANFile(dir + "/lan.json")
		l := &Loop{Kernel: k, Tuner: sys, Clock: clk, Memory: tune.MemoryLow, Firewall: ctl, Mode: mc}
		go func() { _ = w.Run(ctx) }()
		go l.Run(ctx)
		if r := mc.Call(ctx, ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "lan0", WAN: "v0", ChangeID: "m1", DeadlineS: 60}); !r.Applied {
			t.Fatalf("router: %+v (firewall %+v)", r, l.Status().Firewall)
		}
		apNet := lanGW.As4()
		apNet[2]++
		ap := netip.PrefixFrom(netip.AddrFrom4(apNet), 24)
		if !hasAddr(t, ctx, be, ap) {
			t.Fatalf("no access point address %v", ap)
		}
		mu.Lock()
		if len(served) != 1 || served[0].Addr != ap || served[0].Lease != time.Hour || !ap.Contains(served[0].Start) ||
			len(served[0].DNS) != 1 || served[0].DNS[0] != ap.Addr() { // the forwarder on the segment

			t.Fatalf("access point DHCP %+v", served)
		}
		mu.Unlock()
		if b, err := os.ReadFile(dir + "/lan.json"); err != nil || !strings.Contains(string(b), `"segments":[{"link":"wl0","addr":"`+ap.String()+`"}]`) { // #nosec G304 -- the test's own file
			t.Fatalf("published segments: %s %v", b, err)
		}
		if cur := mc.ap.cur; cur == nil || cur.WLAN != "wl0" { // the rules of WLAN: firewall's TestRouterModelWLAN
			t.Fatalf("the access point is not in the router's links: %+v", cur)
		}
		clk.Advance(61 * time.Second)
		waitMode(t, ctx, l, link.ModeStandalone)
		if hasAddr(t, ctx, be, ap) {
			t.Fatal("the access point address stayed after the revert")
		}
	})
}
