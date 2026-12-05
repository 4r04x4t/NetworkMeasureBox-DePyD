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
	checkShareDHCP(t, b, "192.168.77.1/24", "192.168.77.100", "192.168.77.200")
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

// checkShareDHCP: the shared port is served from the share's own address and range.
func checkShareDHCP(t *testing.T, b *bed, addr, start, end string) {
	t.Helper()
	if b.dhcp == nil || b.dhcp.link != "eth0" || b.dhcp.plan.Addr.String() != addr || b.dhcp.plan.Start.String() != start || b.dhcp.plan.End.String() != end {
		t.Fatalf("DHCP: %+v", b.dhcp)
	}
	<-b.dhcp.running
}

// GAPS-LAST: wifi_share.address is the shared port's own address (Python's range from it); a
// public address is refused before anything changes; the owner's own router mode keeps the
// [network] plan.
func TestShareAddress(t *testing.T) {
	b := shareBed(t, map[string]string{"wifi_share.enabled": "true", "wifi_share.lan_interface": "eth0", "wifi_share.address": "10.77.0.1/16"}, false)
	if v := b.share(); v.State != ShareActive || v.Upstream != UpstreamWiFi {
		t.Fatalf("share: %+v", v)
	}
	checkShareDHCP(t, b, "10.77.0.1/16", "10.77.0.100", "10.77.0.200")
	bad := shareBed(t, map[string]string{"wifi_share.enabled": "true", "wifi_share.address": "203.0.113.1/24"}, false)
	if v := bad.share(); v.State != ShareInvalid || bad.ctl.sw.Active() != link.ModeStandalone {
		t.Fatalf("public address: %+v", v)
	}
	if a := bad.ctl.netCall(context.Background(), NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wifi_share.address": "8.8.8.1/24"}}, bad.clk.Mono()); a.Code != CodeBadValue {
		t.Fatalf("set public address: %+v", a)
	}
	own := shareBed(t, map[string]string{"wifi_share.address": "10.77.0.1/16"}, false)
	if a := own.call(ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "eth0", WAN: "wlp1", ChangeID: "c1", DeadlineS: 60}); !a.Applied {
		t.Fatalf("owner's router: %+v", a)
	}
	checkDHCPStarted(t, own)
}

// GAPS-LAST: without a Wi-Fi uplink the USB uplink is the share's upstream (Python); router
// mode runs its WAN client on it. USB turned off: no upstream.
func TestShareOverUSB(t *testing.T) {
	web := map[string]string{"wifi_share.enabled": "true", "wifi_share.lan_interface": "eth0", "usb_uplink.enabled": "true"}
	b := shareBed(t, web, false)
	b.kern.snap.Routes = b.kern.snap.Routes[1:] // the station lost its route
	b.kern.snap.Links[4] = rtnl.Link{Index: 4, Name: "enx1", ARPType: 1, Flags: 1, Carrier: true}
	b.ctl.WithUSB(fakeSys(t, t.TempDir(), map[string][2]string{"enx1": {"rndis_host", "18d1"}}))
	v := b.share()
	if v.State != ShareActive || v.Upstream != UpstreamUSB || v.WiFi != "enx1" || b.ctl.ap.cur == nil || b.ctl.ap.cur.WAN != "enx1" {
		t.Fatalf("share over USB: %+v %+v", v, b.ctl.ap.cur)
	}
	if b.ctl.ap.external("enx1") {
		t.Fatal("the USB link taken as the station's: no WAN client would run on it")
	}
	checkShareDHCP(t, b, "192.168.77.1/24", "192.168.77.100", "192.168.77.200")
	if !b.ctl.shareOwned() {
		t.Fatal("router mode over USB not the share's")
	}
	web["usb_uplink.enabled"] = "false"
	raw, _ := json.Marshal(web)
	writeFile(t, b.ctl.net.store.file, string(raw))
	if v := b.share(); v.State != ShareNoWiFi || b.ctl.sw.Active() != link.ModeStandalone {
		t.Fatalf("USB off: %+v %s", v, b.ctl.sw.Active())
	}
}
