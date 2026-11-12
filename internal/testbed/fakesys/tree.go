package fakesys

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
)

// Device is a device of a fixture tree: the edge devices of F-04d 4.15 (a USB tether with
// rndis_host, a cdc_ether dongle, a PCI NIC without a driver).
type Device struct {
	Link    string // network interface name; "" when no driver made one (a NIC without a driver)
	Index   int    // the interface index (ifindex); lo is 1, so a fixture's interfaces start at 2
	Bus     string // usb or pci
	BusPath string // the device folder below /sys/devices
	Driver  string // "" when no driver is bound
	Vendor  string // 4 hex digits
	Product string // 4 hex digits
}

// EdgeDevices are the edge devices of F-04d 4.15. The ids are public vendor ids (0bda is the
// vendor F-04d names for the dongle); none is a person's device. Names, indexes and bus paths
// are fixture values in the kernel's form. A PCI NIC without a driver has no network interface:
// the kernel makes one only when a driver binds.
func EdgeDevices() []Device {
	return []Device{
		{Link: "usb0", Index: 2, Bus: "usb", BusPath: "pci0000:00/0000:00:14.0/usb1/1-1/1-1:1.0", Driver: "rndis_host", Vendor: "18d1", Product: "4ee3"},
		{Link: "eth1", Index: 3, Bus: "usb", BusPath: "pci0000:00/0000:00:14.0/usb1/1-2/1-2:2.0", Driver: "cdc_ether", Vendor: "0bda", Product: "8153"},
		{Bus: "pci", BusPath: "pci0000:00/0000:00:1f.6", Vendor: "8086", Product: "15f3"},
	}
}

// pciClassEthernet is the PCI class of an Ethernet controller (class 02, subclass 00): what makes
// the edge PCI device a NIC.
const pciClassEthernet = "0x020000"

// Tree is a profile laid out as files under a test's folder.
type Tree struct {
	Root string
}

// Path returns where an absolute machine path of the fixture lies under the tree. The path is
// cleaned as if the tree were the root folder, so ".." never leads out of it ("/../x" is "/x").
func (t Tree) Path(abs string) string {
	return filepath.Join(t.Root, filepath.FromSlash(path.Clean("/"+abs)))
}

// symlink makes the fixture link at abs point to target (both machine paths) with a relative
// target, as sysfs does ("../../devices/..."), so the tree can be read through a directory handle
// (os.Root, F-04d 4.9.2 OpenDir), which refuses absolute links.
func (t Tree) symlink(target, abs string) error {
	if err := os.MkdirAll(filepath.Dir(t.Path(abs)), 0o750); err != nil {
		return err
	}
	rel, err := filepath.Rel(filepath.Dir(t.Path(abs)), t.Path(target))
	if err != nil {
		return err
	}
	return os.Symlink(rel, t.Path(abs))
}

// TreeOption sets a value of the tree that the profile and the clock do not give.
type TreeOption func(*treeConfig)

type treeConfig struct {
	idle    time.Duration
	idleSet bool
}

// WithIdle sets the idle time of /proc/uptime (its second field: the idle time of all CPUs
// summed). No record gives it as a function of the uptime, so a test that needs /proc/uptime
// says what it is; without it the tree has no /proc/uptime rather than an invented value.
func WithIdle(d time.Duration) TreeOption {
	return func(c *treeConfig) { c.idle, c.idleSet = d, true }
}

// Materialize lays the profile out under a fresh folder of the test: /proc/uptime (with
// WithIdle) and /proc/sys/kernel/random/boot_id from the fake clock, and each device in the
// kernel's sysfs shape (5.2.4). Only what the record, the clock and the options give is written.
func (p Profile) Materialize(t testing.TB, c *clock.FakeClock, opts ...TreeOption) Tree {
	t.Helper()
	var cfg treeConfig
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.idle < 0 {
		t.Fatalf("fakesys: negative idle time %v", cfg.idle)
	}
	tr := Tree{Root: t.TempDir()}
	write := func(abs, content string) {
		full := tr.Path(abs)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatalf("fakesys: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("fakesys: %v", err)
		}
	}
	if bt, ok := c.Boottime(); ok && cfg.idleSet {
		write("/proc/uptime", seconds(bt)+" "+seconds(cfg.idle)+"\n")
	}
	if id, ok := c.BootID(); ok {
		write("/proc/sys/kernel/random/boot_id", id+"\n")
	}
	for _, d := range p.Devices {
		if err := d.layout(tr, write); err != nil {
			t.Fatalf("fakesys: device %s: %v", d.BusPath, err)
		}
	}
	return tr
}

// seconds formats a duration as /proc/uptime does: seconds with two decimals.
func seconds(d time.Duration) string {
	cs := d.Milliseconds() / 10
	return fmt.Sprintf("%d.%02d", cs/100, cs%100)
}

// layout writes one device as the kernel shows it: the device folder with its uevent, ids,
// subsystem link and driver link, /sys/bus/<bus>/devices/<name>, and, when a driver made an
// interface, <device>/net/<link> (uevent INTERFACE and IFINDEX, ifindex, the device link) with
// /sys/class/net/<link> pointing at it. Every link is relative, as in sysfs.
func (d Device) layout(tr Tree, write func(abs, content string)) error {
	dev := "/sys/devices/" + d.BusPath
	bus := "/sys/bus/" + d.Bus
	write(dev+"/uevent", d.deviceUevent())
	if d.Bus == "usb" {
		write(path.Dir(dev)+"/idVendor", d.Vendor+"\n")
		write(path.Dir(dev)+"/idProduct", d.Product+"\n")
	} else {
		write(dev+"/vendor", "0x"+d.Vendor+"\n")
		write(dev+"/device", "0x"+d.Product+"\n")
		write(dev+"/class", pciClassEthernet+"\n")
	}
	links := [][2]string{{bus, dev + "/subsystem"}, {dev, bus + "/devices/" + path.Base(dev)}}
	if d.Driver != "" {
		links = append(links, [2]string{bus + "/drivers/" + d.Driver, dev + "/driver"})
		if err := os.MkdirAll(tr.Path(bus+"/drivers/"+d.Driver), 0o750); err != nil {
			return err
		}
	}
	if d.Link != "" {
		netDir := dev + "/net/" + d.Link
		write(netDir+"/uevent", fmt.Sprintf("INTERFACE=%s\nIFINDEX=%d\n", d.Link, d.Index))
		write(netDir+"/ifindex", fmt.Sprintf("%d\n", d.Index))
		links = append(links, [2]string{dev, netDir + "/device"}, [2]string{netDir, "/sys/class/net/" + d.Link})
	}
	for _, l := range links {
		if err := tr.symlink(l[0], l[1]); err != nil {
			return err
		}
	}
	return nil
}

// deviceUevent is the device's own uevent: the device type of a USB interface, the bound
// driver, and for PCI the class, id and slot the kernel writes. Fields the fixture does not know
// (the USB product's release, a PCI subsystem id) are left out.
func (d Device) deviceUevent() string {
	var b strings.Builder
	if d.Bus == "usb" {
		b.WriteString("DEVTYPE=usb_interface\n")
	}
	if d.Driver != "" {
		fmt.Fprintf(&b, "DRIVER=%s\n", d.Driver)
	}
	if d.Bus == "pci" {
		fmt.Fprintf(&b, "PCI_CLASS=%s\nPCI_ID=%s:%s\nPCI_SLOT_NAME=%s\n", strings.TrimPrefix(pciClassEthernet, "0x0"),
			strings.ToUpper(d.Vendor), strings.ToUpper(d.Product), path.Base(d.BusPath))
	}
	return b.String()
}
