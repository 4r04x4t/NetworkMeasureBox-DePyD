// Package usbwan finds the USB uplinks of nmb-netd (package USBUP; Python's
// netd/usb_uplink.py and modes.py _usb_wan_candidate): a phone shared over USB (rndis_host,
// ipheth, cdc_ncm, cdc_ether) or a 4G stick in NCM or ECM mode (cdc_ncm, huawei_cdc_ncm,
// cdc_ether). A link is a candidate by its device's kernel driver, read from sysfs below a root
// the caller gives (a test hands in a tree of its own), never by its name. A CDC link whose USB
// device is a known Ethernet dongle maker's is a wired port, not an uplink.
package usbwan

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
	"nmb/internal/netx"
)

// Priorities of usb_uplink.priority.
const (
	PriorityBackup    = "backup"    // the WAN only when the cable has no router (Python)
	PriorityPreferred = "preferred" // the WAN before the cable
)

// Keys are the web's keys of the USB uplink (section-qualified; netd's timed net.set).
var Keys = []string{"usb_uplink.enabled", "usb_uplink.interface", "usb_uplink.priority"}

// fileLimit bounds one sysfs file read.
const fileLimit = 4 << 10

// drivers is the allow-list of USB network drivers of phones and modems.
func drivers() []string {
	return []string{"cdc_ether", "cdc_ncm", "huawei_cdc_ncm", "ipheth", "rndis_host"}
}

// cdc are the class drivers an Ethernet dongle uses too.
func cdc() []string { return []string{"cdc_ether", "cdc_ncm"} }

// dongleVendors are USB vendor ids of Ethernet dongle makers (Realtek, ASIX, Microchip, D-Link,
// Linksys, ICS, Lenovo; as the speed runner's link facts).
func dongleVendors() []string {
	return []string{"0bda", "0b95", "0424", "2001", "13b1", "0fe6", "17ef"}
}

// Candidate is one USB uplink link.
type Candidate struct {
	Link    string `json:"link"`
	Driver  string `json:"driver"`
	Carrier bool   `json:"carrier"`
}

// Driver is the allow-listed USB driver of link below classNet ("": not a USB uplink).
func Driver(classNet, link string) string {
	if classNet == "" || !netx.ValidLink(link) {
		return ""
	}
	dir := filepath.Join(classNet, link)
	drv := ueventValue(filepath.Join(dir, "device", "uevent"), "DRIVER")
	if !slices.Contains(drivers(), drv) {
		return ""
	}
	if slices.Contains(cdc(), drv) {
		// The USB device is the parent of the interface the device link names; ".." is
		// resolved by the kernel after the link, so the path is not cleaned.
		vendor, _ := readSmall(dir + "/device/../idVendor")
		if slices.Contains(dongleVendors(), strings.ToLower(strings.TrimSpace(vendor))) {
			return ""
		}
	}
	return drv
}

// Wireless reports whether link's uevent says DEVTYPE=wlan.
func Wireless(classNet, link string) bool {
	if classNet == "" || !netx.ValidLink(link) {
		return false
	}
	return ueventValue(filepath.Join(classNet, link, "uevent"), "DEVTYPE") == "wlan"
}

func ueventValue(path, name string) string {
	text, err := readSmall(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// readSmall reads a sysfs file of at most fileLimit bytes.
func readSmall(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- below the caller's class folder, a checked link name
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, fileLimit+1))
	if err != nil {
		return "", err
	}
	if len(b) > fileLimit {
		return "", errors.New("usbwan: file over its limit")
	}
	return string(b), nil
}

// Config is the checked USB uplink settings.
type Config struct {
	Enabled   bool
	Interface string // "": auto, the first candidate with a carrier
	Priority  string
}

// Load checks the raw values (section-qualified names) by the settings' own rules; absent keys
// take their defaults.
func Load(raw map[string]string) (Config, error) {
	t := schema.Load()
	v := map[string]string{}
	for _, k := range Keys {
		key, ok := t.Lookup(k)
		if !ok {
			return Config{}, fmt.Errorf("%s: not in the spec", k)
		}
		text, found := raw[k]
		if !found {
			text, _ = key.Effective()
		}
		res := value.Check(key, text)
		if !res.OK {
			return Config{}, fmt.Errorf("%s: invalid", k)
		}
		v[k] = res.Text
	}
	c := Config{Enabled: v["usb_uplink.enabled"] == "true", Interface: v["usb_uplink.interface"], Priority: v["usb_uplink.priority"]}
	if c.Interface == "auto" {
		c.Interface = ""
	}
	return c, nil
}

// Pick is the USB uplink to use: none while off; the named link only when it is a candidate
// with a carrier; else the first candidate with a carrier (cands in name order).
func Pick(c Config, cands []Candidate) (Candidate, bool) {
	if !c.Enabled {
		return Candidate{}, false
	}
	for _, x := range cands {
		if x.Carrier && (c.Interface == "" || c.Interface == x.Link) {
			return x, true
		}
	}
	return Candidate{}, false
}
