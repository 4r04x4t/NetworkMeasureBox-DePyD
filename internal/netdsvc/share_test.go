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
	"nmb/internal/netd/firewall"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// shareBed is the mode bed with a Wi-Fi client link wlp1 (DEVTYPE wlan in a fake sysfs) that
// has an address and the default route, and the web's values web. eth0 keeps its own default
// route only with ownRoute.
func shareBed(t *testing.T, web map[string]string, ownRoute bool) *bed {
	t.Helper()
	dir, root := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil { // #nosec G302 -- a folder; refused as root's when group-writable
		t.Fatal(err)
	}
	raw, _ := json.Marshal(web)
	writeFile(t, filepath.Join(dir, "network.json"), string(raw))
	b := newBed(t, dir)
	sn := b.kern.snap
	sn.Links[6] = rtnl.Link{Index: 6, Name: "wlp1", ARPType: 1, Flags: 1, Carrier: true}
	sn.Addrs = append(sn.Addrs, rtnl.Addr{Link: 6, Prefix: netip.MustParsePrefix("203.0.113.20/24")})
	routes := []rtnl.Route{{Family: 2, Table: rtnl.TableMain, Dst: netip.MustParsePrefix("0.0.0.0/0"),
		Gateway: netip.MustParseAddr("203.0.113.1"), Link: 6, Metric: 600, Protocol: 16}}
	for _, r := range sn.Routes {
		if r.Link != 2 || ownRoute {
			routes = append(routes, r)
		}
	}
	sn.Routes = routes
	cn := filepath.Join(t.TempDir(), "net")
	for _, l := range []string{"wlp1", "eth0", "eth1"} {
		if err := os.MkdirAll(filepath.Join(cn, l), 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(cn, "wlp1", "uevent"), "DEVTYPE=wlan\nINTERFACE=wlp1\n")
	b.ctl.WithNet(speedconf.Source{Folder: root, Owner: uint32(os.Getuid())}, filepath.Join(dir, "network.json"), filepath.Join(dir, "network.pending.json")) // #nosec G115 -- a uid fits
	b.ctl.WithUSB(cn)
	return b
}

func (b *bed) share() ShareView {
	b.ctl.shareSync(context.Background())
	return *b.ctl.shareView()
}

// USBUP-8: the share builds router mode over the Wi-Fi client link (NAT on, the LAN served, no
// WAN client and no MAC change on the Wi-Fi link) and ends it when turned off.
// checkShareRouter: router mode runs over the station's link with NAT and forwarding, without a
// WAN client or a MAC change on that link.
func checkShareRouter(t *testing.T, b *bed) {
	t.Helper()
	if cur := b.ctl.ap.cur; cur.WAN != "wlp1" || cur.LAN != "eth0" || !b.be.tables[firewall.TableNAT] || !b.fwd.on {
		t.Fatalf("router: %+v %v %v", cur, b.be.tables, b.fwd.on)
	}
	if b.ctl.ap.wan != nil || b.ctl.ap.wanMAC != nil {
		t.Fatal("a WAN client or a MAC change on the station's link")
	}
}

func TestShareOnOff(t *testing.T) {
	on := map[string]string{"wifi_share.enabled": "true", "wifi_share.lan_interface": "eth0"}
	b := shareBed(t, on, false)
	v := b.share()
	if v.State != ShareActive || v.WiFi != "wlp1" || v.LAN != "eth0" || b.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("share: %+v %s", v, b.ctl.sw.Active())
	}
	checkShareRouter(t, b)
	checkDHCPStarted(t, b)
	if v := b.share(); v.State != ShareActive || b.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("kept: %+v", v)
	}
	writeFile(t, b.ctl.net.store.file, `{}`)
	if v := b.share(); v.State != ShareOff || b.ctl.sw.Active() != link.ModeStandalone || b.be.tables[firewall.TableNAT] {
		t.Fatalf("off: %+v %s", v, b.ctl.sw.Active())
	}
}

// USBUP-9: refusals: no Wi-Fi uplink, a port with its own router, the Wi-Fi link as the port,
// network.mode deciding, and the owner's own router mode over Wi-Fi is not ended by the share.
func TestShareRefusals(t *testing.T) {
	on := map[string]string{"wifi_share.enabled": "true", "wifi_share.lan_interface": "eth0"}
	if v := shareBed(t, on, true).share(); v.State != ShareOwnInternet {
		t.Fatalf("own router on the port: %+v", v)
	}
	named := map[string]string{"wifi_share.enabled": "true", "wifi_share.lan_interface": "wlp1"}
	if v := shareBed(t, named, false).share(); v.State != ShareNoPort {
		t.Fatalf("Wi-Fi as the port: %+v", v)
	}
	owned := map[string]string{"wifi_share.enabled": "true", "mode": "router"}
	if v := shareBed(t, owned, false).share(); v.State != ShareModeOwned {
		t.Fatalf("network.mode: %+v", v)
	}
	b := shareBed(t, on, false)
	b.kern.snap.Routes = b.kern.snap.Routes[1:] // the station lost its route
	if v := b.share(); v.State != ShareNoWiFi || b.ctl.sw.Active() != link.ModeStandalone {
		t.Fatalf("no Wi-Fi: %+v", v)
	}
	b = shareBed(t, map[string]string{}, false)
	if a := b.call(ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "eth0", WAN: "wlp1", ChangeID: "c1", DeadlineS: 60}); !a.Applied {
		t.Fatalf("owner's router: %+v", a)
	}
	_ = b.ctl.sw.Confirm("c1")
	if v := b.share(); v.State != ShareOff || b.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("the owner's router mode was ended: %+v", v)
	}
}

// USBUP-10: turning the share on is a timed change: applied at once, undone with the share
// after 300 s unless kept; a bad value is refused before anything changes.
func TestShareTimed(t *testing.T) {
	b := shareBed(t, map[string]string{}, false)
	ctx := context.Background()
	if a := b.ctl.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wifi_share.enabled": "maybe"}}, b.clk.Mono()); a.Code != CodeBadValue {
		t.Fatalf("bad value: %+v", a)
	}
	a := b.ctl.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c2", Values: map[string]string{"wifi_share.enabled": "true"}}, b.clk.Mono())
	if !a.Applied || b.ctl.sw.Active() != link.ModeRouter || b.ctl.shareView().LAN != "eth0" {
		t.Fatalf("set: %+v %s %+v", a, b.ctl.sw.Active(), b.ctl.shareView())
	}
	b.clk.Advance(mode.DefaultDeadline + time.Second)
	b.ctl.tick(ctx, b.clk.Mono())
	if b.ctl.sw.Active() != link.ModeStandalone || b.ctl.shareView().State != ShareOff {
		t.Fatalf("not undone: %s %+v", b.ctl.sw.Active(), b.ctl.shareView())
	}
}
