// Package netdrivers lists the box's hardware network interfaces with their bus, vendor and
// device ids and the driver bound to each (package GAPS-4 item 6; Python's netd/drivers.py
// detect_all_physical_interfaces). It reads sysfs only, never runs a program and never loads or
// installs anything. Every value read is checked against its form; a value of another form is
// left out, so nothing the kernel or a device names reaches a page or a chat unchecked.
package netdrivers

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Bounds.
const (
	MaxIfaces = 64
	maxValue  = 64
)

// Iface is one hardware-backed network interface.
type Iface struct {
	Name     string `json:"name"`
	Bus      string `json:"bus"`              // pci, usb, sdio, platform, … ("" not known)
	Vendor   string `json:"vendor,omitempty"` // 4 lowercase hex digits
	Device   string `json:"device,omitempty"`
	Driver   string `json:"driver"` // "" when no driver is bound
	Wireless bool   `json:"wireless"`
	Chip     string `json:"chip,omitempty"` // a known chipset's name
}

var (
	ifaceForm  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,15}$`)
	nameForm   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	hexForm    = regexp.MustCompile(`^(0x)?[0-9a-fA-F]{4}$`)
	virtPrefix = []string{"lo", "docker", "veth", "br", "tun", "tap", "wg", "dummy", "ppp"}
)

// Scan lists the interfaces under root (/sys/class/net) that have a device, sorted by name.
func Scan(root string) []Iface {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Iface
	for _, e := range ents {
		if len(out) == MaxIfaces {
			break
		}
		if i, ok := one(root, e.Name()); ok {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

func virtual(name string) bool {
	for _, p := range virtPrefix {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// one reads an interface; false when it has no device or a bad name.
func one(root, name string) (Iface, bool) {
	if !ifaceForm.MatchString(name) || virtual(name) {
		return Iface{}, false
	}
	dev := filepath.Join(root, name, "device")
	if _, err := os.Stat(dev); err != nil {
		return Iface{}, false
	}
	i := Iface{Name: name, Bus: linkName(filepath.Join(dev, "subsystem")), Driver: linkName(filepath.Join(dev, "driver"))}
	_, err1 := os.Stat(filepath.Join(root, name, "wireless"))
	_, err2 := os.Stat(filepath.Join(root, name, "phy80211"))
	i.Wireless = err1 == nil || err2 == nil
	switch i.Bus {
	case "pci":
		i.Vendor, i.Device = hexValue(filepath.Join(dev, "vendor")), hexValue(filepath.Join(dev, "device"))
	case "usb": // the interface's parent is the USB device
		if real, err := filepath.EvalSymlinks(dev); err == nil {
			up := filepath.Dir(real)
			i.Vendor, i.Device = hexValue(filepath.Join(up, "idVendor")), hexValue(filepath.Join(up, "idProduct"))
		}
	}
	if i.Vendor == "" || i.Device == "" {
		i.Vendor, i.Device = "", ""
	}
	i.Chip = Chip(i.Vendor, i.Device)
	return i, true
}

// linkName is the last element of a symbolic link's target when it is a plain name.
func linkName(p string) string {
	t, err := os.Readlink(p)
	if err != nil {
		return ""
	}
	if b := filepath.Base(t); nameForm.MatchString(b) {
		return b
	}
	return ""
}

// hexValue is a 4-digit hex id file as lowercase digits without 0x; "" when of another form.
func hexValue(p string) string {
	f, err := os.Open(p) // #nosec G304 -- a sysfs attribute below the interface's own device
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxValue))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if !hexForm.MatchString(v) {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(v, "0x"))
}
