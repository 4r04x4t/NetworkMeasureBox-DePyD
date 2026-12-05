//go:build !router

package netdsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/platform/linux/rtnl"
)

// fakeSys makes root/class/net/<link> whose device is a USB interface of driver (vendor: the
// USB device's idVendor); it answers the class folder.
func fakeSys(t *testing.T, root string, links map[string][2]string) string {
	t.Helper()
	cn := filepath.Join(root, "class", "net")
	for link, dv := range links {
		dir, intf := filepath.Join(cn, link), filepath.Join(root, "devices", link, "1-1:1.0")
		for _, d := range []string{dir, intf} {
			if err := os.MkdirAll(d, 0o755); err != nil { // #nosec G301 -- the mode the code under test expects of a fixture
				t.Fatal(err)
			}
		}
		writeFile(t, filepath.Join(dir, "uevent"), "INTERFACE="+link+"\n")
		writeFile(t, filepath.Join(intf, "uevent"), "DRIVER="+dv[0]+"\n")
		writeFile(t, filepath.Join(intf, "..", "idVendor"), dv[1]+"\n")
		if err := os.Symlink(intf, filepath.Join(dir, "device")); err != nil {
			t.Fatal(err)
		}
	}
	return cn
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil { // #nosec G306 -- a test's sysfs tree
		t.Fatal(err)
	}
}

// usbBed is the mode bed with a phone on enx1 (rndis_host) and a Realtek dongle in ECM mode on enx3,
// the web's values web and the class folder of a fake sysfs.
func usbBed(t *testing.T, web map[string]string) *bed {
	t.Helper()
	dir, root := t.TempDir(), t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil { // #nosec G302 -- a folder; refused as root's when group-writable
		t.Fatal(err)
	}
	raw, _ := json.Marshal(web)
	writeFile(t, filepath.Join(dir, "network.json"), string(raw))
	b := newBed(t, dir)
	b.kern.snap.Links[4] = rtnl.Link{Index: 4, Name: "enx1", ARPType: 1, Flags: 1, Carrier: true}
	b.kern.snap.Links[5] = rtnl.Link{Index: 5, Name: "enx3", ARPType: 1, Flags: 1, Carrier: true}
	b.ctl.WithNet(speedconf.Source{Folder: root, Owner: uint32(os.Getuid())}, filepath.Join(dir, "network.json"), filepath.Join(dir, "network.pending.json")) // #nosec G115 -- a uid fits
	b.ctl.WithUSB(fakeSys(t, t.TempDir(), map[string][2]string{"enx1": {"rndis_host", "18d1"}, "enx3": {"cdc_ether", "0bda"}}))
	return b
}

// USBUP-3: with priority preferred the phone is router mode's WAN before the cable; as a
// backup, or turned off, the cable stays the WAN; the dongle is a LAN port.
func TestUSBRouterWAN(t *testing.T) {
	cases := []struct {
		web map[string]string
		wan string
	}{
		{map[string]string{"usb_uplink.enabled": "true", "usb_uplink.priority": "preferred", "wan_interface": "eth1"}, "enx1"},
		{map[string]string{"usb_uplink.enabled": "true", "wan_interface": "eth1"}, "eth1"},
		{map[string]string{"usb_uplink.priority": "preferred", "wan_interface": "eth1"}, "eth1"},
		{map[string]string{"usb_uplink.enabled": "true", "usb_uplink.priority": "preferred", "usb_uplink.interface": "enx3", "wan_interface": "eth1"}, "eth1"},
	}
	for i, c := range cases {
		b := usbBed(t, c.web)
		rl, code := b.ctl.routerLinks()
		if code != "" || rl.WAN != c.wan {
			t.Errorf("case %d: %+v %s, want WAN %s", i, rl, code, c.wan)
		}
	}
	b := usbBed(t, map[string]string{})
	if ports := b.ctl.wiredPorts(b.kern.Current()); len(ports) != 3 || ports[0] != "enx3" {
		t.Fatalf("wired ports: %v", ports) // eth0, eth1 and the dongle; never the phone
	}
}

// USBUP-4: the status part follows the links (a netlink event re-reads them): off, the phone
// ready, gone, and router mode's WAN.
func TestUSBView(t *testing.T) {
	b := usbBed(t, map[string]string{})
	if v := b.ctl.usbView(b.kern.Current()); v.State != USBOff || len(v.Links) != 1 || v.Links[0].Driver != "rndis_host" {
		t.Fatalf("off: %+v", v)
	}
	b = usbBed(t, map[string]string{"usb_uplink.enabled": "true", "usb_uplink.priority": "preferred", "wan_interface": "eth1"})
	if v := b.ctl.usbView(b.kern.Current()); v.State != USBReady || v.Link != "enx1" {
		t.Fatalf("ready: %+v", v)
	}
	ph := b.kern.snap.Links[4]
	ph.Carrier = false
	b.kern.snap.Links[4] = ph
	if v := b.ctl.usbView(b.kern.Current()); v.State != USBNoCarrier {
		t.Fatalf("no carrier: %+v", v)
	}
	delete(b.kern.snap.Links, 4)
	if v := b.ctl.usbView(b.kern.Current()); v.State != USBNoDevice {
		t.Fatalf("unplugged: %+v", v)
	}
	b.kern.snap.Links[4] = rtnl.Link{Index: 4, Name: "enx1", ARPType: 1, Flags: 1, Carrier: true}
	if a := b.call(ModeRequest{Op: OpModeSet, Mode: "router", LAN: "eth0", WAN: "enx1", ChangeID: "c1", DeadlineS: 60}); !a.Applied {
		t.Fatalf("router: %+v", a)
	}
	if v := b.ctl.usbView(b.kern.Current()); v.State != USBWAN {
		t.Fatalf("wan: %+v", v)
	}
	if (&ModeCtl{}).usbView(nil) != nil {
		t.Fatal("a view without a class folder")
	}
}

// USBUP-5: the web's usb_uplink keys go through the timed net.set; a bad value, an unknown key
// of the section and a key root's file sets are refused before anything changes.
func TestUSBNetSet(t *testing.T) {
	m, dir := netBed(t, "[usb_uplink]\ninterface = enx9\n")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	for _, c := range []struct {
		vals map[string]string
		code string
	}{
		{map[string]string{"usb_uplink.priority": "first"}, CodeBadValue},
		{map[string]string{"usb_uplink.daily_limit_mb": "5"}, CodeUnknownKey},
		{map[string]string{"usb_uplink.interface": "enx1"}, CodeLockedByFile},
	} {
		if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: c.vals}, now); a.Code != c.code {
			t.Errorf("%v: %+v, want %s", c.vals, a, c.code)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "network.json")); err == nil {
		t.Fatal("a refused change was stored")
	}
	g := m.netCall(ctx, NetRequest{Op: OpNetGet}, now)
	if g.Values["usb_uplink.interface"] != "enx9" || len(g.Locked) != 1 || g.Locked[0] != "usb_uplink.interface" {
		t.Fatalf("get: %+v", g)
	}
	a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c2", Values: map[string]string{"usb_uplink.enabled": "true", "usb_uplink.priority": "preferred"}}, now)
	if !a.Applied || m.net.pending == nil {
		t.Fatalf("set: %+v", a)
	}
}
