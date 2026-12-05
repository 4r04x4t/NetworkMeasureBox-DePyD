//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/netd/automode"
	"nmb/internal/netd/firewall"
	"nmb/netd/link"
	"nmb/netd/mode"
)

// fakeWAN is the WAN side the auto bed's probes see.
type fakeWAN struct {
	offer, pado, internet bool
	offers                int
}

// autoBed is the mode bed with the web's settings (network.json written by the test) and auto
// mode over fake probes.
func autoBed(t *testing.T, web map[string]string) (*bed, *fakeWAN) {
	t.Helper()
	dir, root := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil { // #nosec G302 -- a folder; refused as root's when group-writable
		t.Fatal(err)
	}
	if web != nil {
		raw, _ := json.Marshal(web)
		if err := os.WriteFile(filepath.Join(dir, "network.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := newBed(t, dir)
	w := &fakeWAN{}
	b.ctl.WithNet(speedconf.Source{Folder: root, Owner: uint32(os.Getuid())}, filepath.Join(dir, "network.json"), filepath.Join(dir, "network.pending.json")) // #nosec G115 -- a uid fits
	b.ctl.WithAuto(AutoProbe{
		Offer: func(context.Context, string, [6]byte, netip.Addr) (bool, error) { w.offers++; return w.offer, nil },
		PADO:  func(context.Context, string, string) bool { return w.pado },
		Internet: func(context.Context, netip.Addr) bool {
			return w.internet
		}}, b.clk)
	b.ctl.ap.wanPlan = b.ctl.wanPlanAuto
	b.ctl.applyChoice(context.Background())
	return b, w
}

// observe runs one observation and its decision on the test's goroutine.
func (b *bed) observe(t *testing.T) ChoiceView {
	t.Helper()
	ctx := context.Background()
	o := b.ctl.auto.observe(ctx, b.ctl.autoInput(b.kern.Current()))
	b.ctl.autoStep(ctx, o, b.clk.Mono())
	return *b.ctl.choiceView()
}

// No router for 90 s: router mode with the LAN served; one DHCP answer on the WAN port: back
// to standalone at once and the LAN's DHCP server stopped.
func TestAutoRouterAndBack(t *testing.T) {
	b, w := autoBed(t, map[string]string{"mode": "auto", "wan_interface": "eth1"})
	if v := b.observe(t); v.Reason != automode.ReasonWaiting || v.WaitS != 90 || b.ctl.sw.Active() != link.ModeStandalone {
		t.Fatalf("first look: %+v %s", v, b.ctl.sw.Active())
	}
	b.clk.Advance(automode.RouterMissing - time.Second)
	if b.observe(t); b.ctl.sw.Active() != link.ModeStandalone {
		t.Fatal("router mode before 90 s")
	}
	b.clk.Advance(time.Second)
	v := b.observe(t)
	if v.Reason != automode.ReasonNoRouter || b.ctl.sw.Active() != link.ModeRouter || b.ctl.ap.cur.LAN != "eth0" || b.ctl.ap.cur.WAN != "eth1" {
		t.Fatalf("no router mode: %+v %s %+v", v, b.ctl.sw.Active(), b.ctl.ap.cur)
	}
	checkDHCPStarted(t, b)
	if st := b.ctl.sw.Status(b.clk.Mono()); st.Pending != nil || st.Last.Reason != mode.ReasonAuto {
		t.Fatalf("status %+v", st)
	}
	checkOfferEndsRouter(t, b, w)
}

// checkOfferEndsRouter: one DHCP answer on the WAN port is standalone at once, the LAN's DHCP
// server, forwarding and NAT stopped.
func checkOfferEndsRouter(t *testing.T, b *bed, w *fakeWAN) {
	t.Helper()
	w.offer = true
	b.clk.Advance(automode.ProbeEvery)
	if v := b.observe(t); v.Reason != automode.ReasonOffer || b.ctl.sw.Active() != link.ModeStandalone {
		t.Fatalf("offer kept router mode: %+v", v)
	}
	if !b.dhcp.stopped || b.ctl.ap.dhcpStatus() != nil || b.fwd.on || b.be.tables[firewall.TableNAT] {
		t.Fatal("DHCP still served beside another DHCP server")
	}
}

// The hard safety rule: while another DHCP server answers, auto mode never builds router mode
// (so never serves DHCP), however long it waits.
func TestAutoNeverServesBesideAnotherServer(t *testing.T) {
	b, w := autoBed(t, map[string]string{"mode": "auto", "wan_interface": "eth1"})
	w.offer, w.pado = true, true
	for range 10 {
		b.observe(t)
		b.clk.Advance(automode.RouterMissing)
	}
	if b.ctl.sw.Active() != link.ModeStandalone || b.dhcp != nil || w.offers < 2 {
		t.Fatalf("mode %s, dhcp %+v, probes %d", b.ctl.sw.Active(), b.dhcp, w.offers)
	}
}

// PPPoE: a login saved and a PADO: router mode at once, dialling PPPoE over the WAN port.
func TestAutoPPPoE(t *testing.T) {
	b, w := autoBed(t, map[string]string{"mode": "auto", "wan_interface": "eth1", "pppoe_user": "u@isp", "pppoe_password": "pw"})
	w.pado = true
	if v := b.observe(t); v.Reason != automode.ReasonPPPoE || v.Uplink != automode.UplinkPPPoE || b.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("%+v %s", v, b.ctl.sw.Active())
	}
	if cfg, err := b.ctl.ap.wanPlan(); err != nil || cfg.Proto != "pppoe" {
		t.Fatalf("WAN plan %+v %v", cfg, err)
	}
}

// An install without network.mode keeps its manual mode: no observation, mode.set works; auto
// and a set mode refuse a mode.set that fights them.
func TestModeChoiceManualAndRefusals(t *testing.T) {
	b, w := autoBed(t, nil)
	if v := b.ctl.choiceView(); v.Choice != ChoiceManual {
		t.Fatalf("upgrade choice %+v", v)
	}
	b.ctl.autoObserve(context.Background())
	if b.ctl.auto.busy || w.offers != 0 {
		t.Fatal("auto mode observed without network.mode = auto")
	}
	if a := b.ctl.handle(context.Background(), modeCall{req: routerReq("m1")}, b.clk.Mono()); !a.Applied {
		t.Fatalf("manual switch: %+v", a)
	}
	for _, c := range []struct {
		choice string
		req    ModeRequest
		code   string
	}{
		{ChoiceAuto, routerReq("m2"), CodeAutoOn},
		{ChoiceStandalone, routerReq("m3"), CodeModeBySetting},
	} {
		raw, _ := json.Marshal(map[string]string{"mode": c.choice})
		if err := os.WriteFile(filepath.Join(b.dir, "network.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if a := b.ctl.handle(context.Background(), modeCall{req: c.req}, b.clk.Mono()); a.Code != c.code {
			t.Errorf("%s: %+v", c.choice, a)
		}
	}
}

// network.mode from the web is timed: router applied at once, undone with its mode after 300 s
// unless confirmed.
func TestModeChoiceTimed(t *testing.T) {
	b, _ := autoBed(t, map[string]string{"wan_interface": "eth1"})
	ctx := context.Background()
	a := b.ctl.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "n1", Values: map[string]string{"mode": "router"}}, b.clk.Mono())
	if !a.Applied || b.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("set: %+v %s", a, b.ctl.sw.Active())
	}
	b.clk.Advance(mode.DefaultDeadline + time.Second)
	b.ctl.tick(ctx, b.clk.Mono())
	if b.ctl.sw.Active() != link.ModeStandalone || b.ctl.choice() != ChoiceManual {
		t.Fatalf("not undone: %s %s", b.ctl.sw.Active(), b.ctl.choice())
	}
	if a := b.ctl.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "n2", Values: map[string]string{"mode": "bridge"}}, b.clk.Mono()); a.Code != CodeBadValue {
		t.Fatalf("bad value: %+v", a)
	}
}

// The confirm tick starts an observation at most every AutoEvery; its result comes back on the
// loop's channel.
func TestAutoTick(t *testing.T) {
	b, w := autoBed(t, map[string]string{"mode": "auto", "wan_interface": "eth1"})
	ctx := context.Background()
	b.ctl.tick(ctx, b.clk.Mono())
	o := <-b.ctl.autoResults()
	b.ctl.autoStep(ctx, o, b.clk.Mono())
	b.clk.Advance(AutoEvery - time.Second)
	b.ctl.tick(ctx, b.clk.Mono())
	if b.ctl.auto.busy || w.offers != 1 || o.WAN != "eth1" {
		t.Fatalf("busy %v probes %d obs %+v", b.ctl.auto.busy, w.offers, o)
	}
	b.clk.Advance(time.Second)
	b.ctl.tick(ctx, b.clk.Mono())
	if !b.ctl.auto.busy {
		t.Fatal("no observation after AutoEvery")
	}
	<-b.ctl.autoResults()
}
