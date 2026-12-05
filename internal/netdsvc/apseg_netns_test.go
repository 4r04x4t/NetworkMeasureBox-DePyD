//go:build !router

package netdsvc

import (
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/lan"
	"nmb/internal/testbed/netns"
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
		wc := b.Node("w")
		r := newLANRig(t, b)
		defer r.close()
		b.Cable(r.a, "wl0", wc, "w0") // stands for the access point's interface
		be, w, sys, ctx, ctl, clk, k, lanGW := r.be, r.w, r.sys, r.ctx, r.ctl, r.clk, r.k, r.lanGW
		dir := t.TempDir()
		lanAddr := netip.PrefixFrom(lanGW, 24)
		rec := &dhcpRecorder{}
		mc := NewModeCtl(ctl, k, be, mode.FileStore{Path: dir + "/pending.json"}, dir+"/mode.json", func() int64 { return 1 }, nil).
			WithLAN(func() (lan.Config, error) { return lan.Config{Addr: lanAddr, Lease: time.Hour}, nil }).
			WithAP(func() string { return "wl0" }, rec.start).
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
		if p := rec.plans(); len(p) != 1 || p[0].Addr != ap || p[0].Lease != time.Hour || !ap.Contains(p[0].Start) ||
			len(p[0].DNS) != 1 || p[0].DNS[0] != ap.Addr() { // the forwarder on the segment
			t.Fatalf("access point DHCP %+v", p)
		}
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

// dhcpRecorder starts fake DHCP services and keeps the plan of each.
type dhcpRecorder struct {
	mu     sync.Mutex
	served []dhcpd.Plan
}

func (r *dhcpRecorder) start(link string, _ [6]byte, p dhcpd.Plan) DHCPServer {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.served = append(r.served, p)
	return &fakeDHCP{link: link, plan: p, running: make(chan struct{})}
}

func (r *dhcpRecorder) plans() []dhcpd.Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]dhcpd.Plan(nil), r.served...)
}
