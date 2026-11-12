package fakesys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func start() time.Time { return time.Date(2026, time.November, 12, 6, 0, 0, 0, time.UTC) }

// F-04d 4.12, 4.15 "one fixture per column", REQ-WP-0154: every column has a profile or the
// reason it has none; every profile names its source, its init system and a tool table; no
// profile exists for a column whose values are all nd.
func TestFakesysProfilePerColumn(t *testing.T) {
	seen := map[string]bool{}
	for _, col := range Columns() {
		if (col.Profile == "") == (col.Reason == "") {
			t.Errorf("column %s: needs exactly one of a profile and a reason", col.Name)
			continue
		}
		if col.Profile == "" {
			continue
		}
		p, err := ByName(col.Profile)
		if err != nil {
			t.Errorf("column %s: %v", col.Name, err)
			continue
		}
		seen[p.Name] = true
		if p.Column != col.Name || p.Source == "" || p.Init == "" || len(p.Tools) == 0 {
			t.Errorf("profile %s: column %q source %q init %q tools %d", p.Name, p.Column, p.Source, p.Init, len(p.Tools))
		}
		for k, v := range p.Facts {
			if v == "" || v == "nd" {
				t.Errorf("profile %s: fact %s written as %q; an undetermined fact is absent", p.Name, k, v)
			}
		}
	}
	if len(seen) != 7 {
		t.Fatalf("%d recorded columns have profiles, want 7", len(seen))
	}
	checkEveryRow(t, seen)
	if _, err := ByName("fedora-iot-44"); !errors.Is(err, ErrUnknownProfile) {
		t.Fatalf("a profile for an all-nd column: %v", err)
	}
}

// checkEveryRow: the recorded columns determine every row of F-04d 4.12 (none of their cells is
// nd), so each of their profiles has every fact. Before round 2 the firewall, network-manager,
// DHCP, WireGuard, bonding and seccomp rows were missing, and Fact answered "not determined".
func checkEveryRow(t *testing.T, profiles map[string]bool) {
	t.Helper()
	for name := range profiles {
		p, _ := ByName(name)
		for _, k := range FactKeys() {
			if _, ok := p.Fact(k); !ok {
				t.Errorf("profile %s: row %q of F-04d 4.12 is determined for its column but absent", name, k)
			}
		}
	}
}

// The edge cases of 5.2.4: a tool outside the listed folders, a missing tool, another init.
func TestEdgeProfiles(t *testing.T) {
	out, _ := ByName("edge-tool-outside-folders")
	if tool, ok := out.Tool("nft"); !ok || !strings.HasPrefix(tool.Path, "/usr/local/") {
		t.Errorf("outside: %+v", tool)
	}
	gw, _ := ByName("edge-tool-group-writable")
	if tool, ok := gw.Tool("nft"); !ok || tool.Unsafe == "" || tool.Path != "/usr/sbin/nft" {
		t.Errorf("group writable: %+v", tool)
	}
	miss, _ := ByName("edge-tool-missing")
	if _, ok := miss.Tool("nft"); ok {
		t.Error("missing: nft present")
	}
	other, _ := ByName("edge-other-init")
	if other.Init == "systemd" || other.Init == "openrc" || other.Init == "procd" {
		t.Errorf("other init: %s", other.Init)
	}
	deb, _ := ByName("debian-13")
	if tool, ok := deb.Tool("nft"); !ok || tool.Path != "" || tool.Version != "1.1.3" {
		t.Errorf("With changed the base profile: %+v", tool)
	}
	if _, ok := deb.Tool("no-such-tool"); ok {
		t.Error("an unlisted tool is present")
	}
}

// F-04d 4.9.1, F-04f 6.4, O-F04-433: the zone database default comes from the base; OpenWrt has
// none (kind posix_tz); a base whose record does not determine it refuses to make a clock.
func TestZoneDatabaseFixtures(t *testing.T) {
	deb, _ := ByName("debian-13")
	c, err := deb.Clock(start(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := clock.ZoneDB{Present: true, Path: "/usr/share/zoneinfo", Version: "2026c", Kind: "tzif"}
	if c.ZoneDatabase() != want {
		t.Errorf("debian %+v", c.ZoneDatabase())
	}
	ow, _ := ByName("openwrt-25.12-armsr-v8")
	c, err = ow.Clock(start(), nil)
	if err != nil || c.ZoneDatabase().Present || c.ZoneDatabase().Kind != "posix_tz" {
		t.Errorf("openwrt %+v %v", c, err)
	}
	c.WithZoneDatabase("/usr/share/zoneinfo", "2026c")
	if !c.ZoneDatabase().Present {
		t.Error("a test could not override the profile default")
	}
	al, _ := ByName("alpine-3.24")
	if _, err := al.Clock(start(), nil); err == nil {
		t.Error("alpine made a clock with an undetermined zone database")
	}
}

// Catalogue row 7 and 5.1.4: /proc/uptime and the boot id of the tree come from the fake clock.
func TestMaterializeFromClock(t *testing.T) {
	deb, _ := ByName("debian-13")
	c, err := deb.Clock(start(), nil, clock.WithUptime(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(deb.Materialize(t, c).Path("/proc/uptime")); !os.IsNotExist(err) {
		t.Fatalf("/proc/uptime without an idle time: %v; want none rather than an invented idle field", err)
	}
	tr := deb.Materialize(t, c, WithIdle(5880*time.Millisecond))
	up, err := os.ReadFile(tr.Path("/proc/uptime"))
	if err != nil || string(up) != "30.00 5.88\n" {
		t.Fatalf("uptime %q %v", up, err)
	}
	id, _ := os.ReadFile(tr.Path("/proc/sys/kernel/random/boot_id"))
	if strings.TrimSpace(string(id)) != "00000001-0000-4000-8000-000000000000" {
		t.Fatalf("boot id %q", id)
	}
	if !strings.HasPrefix(tr.Path("/proc/uptime"), tr.Root) {
		t.Fatal("the tree path left the tree")
	}
}

// edgeTree lays out the edge-device profile.
func edgeTree(t *testing.T) Tree {
	t.Helper()
	p, err := ByName("edge-uplink-devices")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := p.Clock(start(), nil)
	return p.Materialize(t, c)
}

// REQ-RM-0183 (F-06's part): the USB tether and the dongle give their driver facts through the
// tree; the PCI NIC without a driver is a PCI device of the network class with no interface.
func TestFakeUsbUplinkFacts(t *testing.T) {
	tr := edgeTree(t)
	drivers := map[string]string{}
	for _, d := range EdgeDevices() {
		if d.Link == "" {
			continue
		}
		drv, err := os.Readlink(tr.Path("/sys/class/net/" + d.Link + "/device/driver"))
		if err != nil {
			t.Fatalf("%s: %v", d.Link, err)
		}
		drivers[d.Link] = filepath.Base(drv)
	}
	if len(drivers) != 2 || drivers["usb0"] != "rndis_host" || drivers["eth1"] != "cdc_ether" {
		t.Fatalf("drivers %v", drivers)
	}
	vid, _ := os.ReadFile(tr.Path("/sys/devices/pci0000:00/0000:00:14.0/usb1/1-2/idVendor"))
	if strings.TrimSpace(string(vid)) != "0bda" {
		t.Fatalf("dongle vendor %q", vid)
	}
	root, err := os.OpenRoot(tr.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	const nic = "sys/bus/pci/devices/0000:00:1f.6"
	class, err := root.ReadFile(nic + "/class")
	if err != nil || strings.TrimSpace(string(class)) != "0x020000" {
		t.Fatalf("PCI NIC class %q %v", class, err)
	}
	if _, err := root.Lstat(nic + "/driver"); !os.IsNotExist(err) {
		t.Fatalf("the driverless NIC has a driver link: %v", err)
	}
	if _, err := root.Stat(nic + "/net"); !os.IsNotExist(err) {
		t.Fatalf("the driverless NIC has an interface: %v", err)
	}
	deb, _ := ByName("debian-13")
	if len(deb.Devices) != 0 {
		t.Fatal("the debian-13 profile carries devices I-06's guest does not have")
	}
}

// REQ-TS-0205, REQ-CT-0013: the tree has the kernel's shape. Links are relative (as in sysfs), so
// a component that reads it through a directory handle (os.Root, F-04d 4.9.2 OpenDir) gets the
// same answers as from the real /sys; the class uevent holds INTERFACE and IFINDEX, the driver
// is in the device's uevent, and <net>/device leads to the device. Before the fix os.Root refused
// every link with "path escapes from parent" and DRIVER was in the class uevent.
func TestTreeReadableThroughRoot(t *testing.T) {
	tr := edgeTree(t)
	root, err := os.OpenRoot(tr.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, d := range EdgeDevices() {
		if d.Link == "" {
			continue
		}
		target, err := os.Readlink(tr.Path("/sys/class/net/" + d.Link))
		if err != nil || filepath.IsAbs(target) {
			t.Fatalf("%s links to %q (%v); want a relative link as in sysfs", d.Link, target, err)
		}
		ue, err := root.ReadFile("sys/class/net/" + d.Link + "/uevent")
		want := fmt.Sprintf("INTERFACE=%s\nIFINDEX=%d\n", d.Link, d.Index)
		if err != nil || string(ue) != want {
			t.Fatalf("%s class uevent through os.Root: %q, %v; want %q", d.Link, ue, err, want)
		}
		dev, err := root.ReadFile("sys/class/net/" + d.Link + "/device/uevent")
		if err != nil || !strings.Contains(string(dev), "DRIVER="+d.Driver+"\n") {
			t.Fatalf("%s device uevent: %q, %v", d.Link, dev, err)
		}
		for _, p := range []string{"sys/class/net/" + d.Link + "/device/driver", "sys/devices/" + d.BusPath + "/driver",
			"sys/devices/" + d.BusPath + "/subsystem"} {
			if _, err := root.Stat(p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
	}
}

// A machine path with ".." never leads out of the tree.
func TestTreePathStaysInTree(t *testing.T) {
	tr := Tree{Root: t.TempDir()}
	for _, p := range []string{"/../../outside", "../x", "/proc/../../../etc/passwd"} {
		got := tr.Path(p)
		if rel, err := filepath.Rel(tr.Root, got); err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("Path(%q) = %s, outside %s", p, got, tr.Root)
		}
	}
}
