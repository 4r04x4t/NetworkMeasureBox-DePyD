package usbwan

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeLink makes classNet/<link> with a device link to a USB interface of driver whose USB
// device has vendor ("": a link without a device, as a bridge).
func fakeLink(t *testing.T, root, link, driver, vendor, devtype string) {
	t.Helper()
	classNet := filepath.Join(root, "class", "net")
	dir := filepath.Join(classNet, link)
	must(t, os.MkdirAll(dir, 0o755))                                                                                // #nosec G301 -- the mode the code under test expects of a fixture
	must(t, os.WriteFile(filepath.Join(dir, "uevent"), []byte("INTERFACE="+link+"\nDEVTYPE="+devtype+"\n"), 0o644)) // #nosec G306 -- the mode the code under test expects of a fixture
	if driver == "" {
		return
	}
	usbdev := filepath.Join(root, "devices", link+"-dev")
	intf := filepath.Join(usbdev, "1-1:1.0")
	must(t, os.MkdirAll(intf, 0o755))                                                                                 // #nosec G301 -- the mode the code under test expects of a fixture
	must(t, os.WriteFile(filepath.Join(usbdev, "idVendor"), []byte(vendor+"\n"), 0o644))                              // #nosec G306 -- the mode the code under test expects of a fixture
	must(t, os.WriteFile(filepath.Join(intf, "uevent"), []byte("DEVTYPE=usb_interface\nDRIVER="+driver+"\n"), 0o644)) // #nosec G306 -- the mode the code under test expects of a fixture
	must(t, os.Symlink(intf, filepath.Join(dir, "device")))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// USBUP-1: a link is an uplink by its driver on the allow-list, never by its name; a CDC
// Ethernet dongle and other drivers are refused.
func TestDriverAllowList(t *testing.T) {
	root := t.TempDir()
	fakeLink(t, root, "enx1", "rndis_host", "18d1", "")
	fakeLink(t, root, "eth9", "ipheth", "05ac", "")
	fakeLink(t, root, "wwx2", "cdc_ncm", "12d1", "")
	fakeLink(t, root, "usb0", "r8152", "0bda", "")     // a dongle named usb0: not an uplink
	fakeLink(t, root, "enx3", "cdc_ether", "0bda", "") // a Realtek dongle in ECM mode
	fakeLink(t, root, "usb1", "", "", "")              // no device
	fakeLink(t, root, "wlp1", "iwlwifi", "", "wlan")
	cn := filepath.Join(root, "class", "net")
	want := map[string]string{"enx1": "rndis_host", "eth9": "ipheth", "wwx2": "cdc_ncm", "usb0": "", "enx3": "", "usb1": "", "wlp1": "", "../x": ""}
	for link, drv := range want {
		if got := Driver(cn, link); got != drv {
			t.Errorf("%s: %q, want %q", link, got, drv)
		}
	}
	if Driver("", "enx1") != "" || !Wireless(cn, "wlp1") || Wireless(cn, "enx1") {
		t.Fatal("root or wireless")
	}
}

// USBUP-2: settings: off picks nothing; a named link only as a candidate with a carrier.
func TestLoadPick(t *testing.T) {
	c, err := Load(map[string]string{})
	if err != nil || c.Enabled || c.Interface != "" || c.Priority != PriorityBackup {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if _, err := Load(map[string]string{"usb_uplink.priority": "first"}); err == nil {
		t.Fatal("a bad priority loaded")
	}
	cands := []Candidate{{Link: "enx1", Carrier: false}, {Link: "enx2", Carrier: true}}
	if _, ok := Pick(c, cands); ok {
		t.Fatal("picked while off")
	}
	c, _ = Load(map[string]string{"usb_uplink.enabled": "true", "usb_uplink.priority": "preferred"})
	if x, ok := Pick(c, cands); !ok || x.Link != "enx2" {
		t.Fatalf("auto: %+v", x)
	}
	c.Interface = "enx1"
	if _, ok := Pick(c, cands); ok {
		t.Fatal("picked a named link without carrier")
	}
	c.Interface = "eth0"
	if _, ok := Pick(c, cands); ok {
		t.Fatal("picked a link that is no candidate")
	}
}

func FuzzUevent(f *testing.F) {
	f.Add("DRIVER=cdc_ncm\nX=1")
	f.Fuzz(func(t *testing.T, s string) {
		p := filepath.Join(t.TempDir(), "u")
		if os.WriteFile(p, []byte(s), 0o644) != nil { // #nosec G306 -- the mode the code under test expects of a fixture
			return
		}
		_ = ueventValue(p, "DRIVER")
	})
}
