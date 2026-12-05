package netdrivers

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeSys builds a /sys/class/net with a PCI Ethernet port, a USB adapter, an interface without
// a driver, a virtual one and one with forged values.
func fakeSys(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	net := filepath.Join(base, "class", "net")
	mk := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put := func(p, v string) {
		mk(filepath.Dir(p))
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, p string) {
		mk(filepath.Dir(p))
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	dev := func(name, devPath, bus, driver string) {
		mk(devPath)
		link(filepath.Join(base, "bus", bus), filepath.Join(devPath, "subsystem"))
		if driver != "" {
			link(filepath.Join(base, "drivers", driver), filepath.Join(devPath, "driver"))
		}
		link(devPath, filepath.Join(net, name, "device"))
	}
	pci := filepath.Join(base, "devices", "pci0", "0000:01:00.0")
	dev("enp1s0", pci, "pci", "r8169")
	put(filepath.Join(pci, "vendor"), "0x10ec\n")
	put(filepath.Join(pci, "device"), "0x8168\n")
	usbDev := filepath.Join(base, "devices", "usb1", "1-1")
	put(filepath.Join(usbDev, "idVendor"), "0bda\n")
	put(filepath.Join(usbDev, "idProduct"), "8153\n")
	dev("eth1", filepath.Join(usbDev, "1-1:1.0"), "usb", "r8152")
	wl := filepath.Join(base, "devices", "pci0", "0000:02:00.0")
	dev("wlan0", wl, "pci", "")
	put(filepath.Join(wl, "vendor"), "<b>x</b>")
	put(filepath.Join(wl, "device"), "0x2723")
	mk(filepath.Join(net, "wlan0", "wireless"))
	dev("docker0", filepath.Join(base, "devices", "virtual", "d"), "pci", "bridge")
	mk(filepath.Join(net, "veth1"))
	return net
}

func TestScan(t *testing.T) {
	got := Scan(fakeSys(t))
	want := []Iface{
		{Name: "enp1s0", Bus: "pci", Vendor: "10ec", Device: "8168", Driver: "r8169", Chip: "Realtek RTL8168/8111 Gigabit Ethernet"},
		{Name: "eth1", Bus: "usb", Vendor: "0bda", Device: "8153", Driver: "r8152", Chip: "Realtek RTL8153 USB Gigabit Ethernet"},
		{Name: "wlan0", Bus: "pci", Wireless: true}, // no driver bound; a forged vendor leaves both ids out
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if Scan(filepath.Join(t.TempDir(), "none")) != nil {
		t.Fatal("a missing folder listed something")
	}
}
