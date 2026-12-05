package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"nmb/internal/netx"
	"nmb/internal/speed/budget"
)

// ueventLimit bounds a uevent file of sysfs (a few lines of KEY=value).
const ueventLimit = 4 << 10

// SysLinks are the link facts from the kernel's files (brief M-04a D5, D6), through the paths of
// netx.Sources (a test hands in files of its own).
type SysLinks struct{ Src netx.Sources }

// Route is the link of the default route of family 4 or 6 (netx.DefaultRoute4, DefaultRoute6).
func (l SysLinks) Route(family int) (string, error) {
	var rt netx.Route
	var err error
	if family == 6 {
		rt, err = netx.DefaultRoute6(l.Src)
	} else {
		rt, err = netx.DefaultRoute4(l.Src)
	}
	if err != nil {
		return "", err
	}
	if !netx.ValidLink(rt.Link) {
		return "", netx.ErrBadLink
	}
	return rt.Link, nil
}

// TopoFile is nmb-netd's published LAN topology (netdsvc.TopoFile, package GAPS-6 item 7).
var TopoFile = "/run/nmb-netd/topology.json"

// topoMax bounds the topology file.
const topoMax = 512

// monitorOf is the device whose counters include the traffic forwarded through link: when link
// holds the box's address in netd's bridge or bond, its uplink (a bridge counts only frames for
// the box itself); else link.
func monitorOf(link string) string {
	f, err := os.Open(TopoFile) // #nosec G304 -- netd's fixed runtime file
	if err != nil {
		return link
	}
	defer func() { _ = f.Close() }()
	var t struct {
		IP      string `json:"ip_device"`
		Monitor string `json:"monitor_device"`
	}
	if json.NewDecoder(io.LimitReader(f, topoMax)).Decode(&t) != nil || t.IP != link || !netx.ValidLink(t.Monitor) {
		return link
	}
	return t.Monitor
}

// Bytes is rx_bytes + tx_bytes of the link (netx.LinkCounters); a bridge or bond of netd's
// topology is read at its uplink (monitorOf).
func (l SysLinks) Bytes(link string) (uint64, error) {
	c, err := netx.LinkCounters(l.Src, monitorOf(link))
	if err != nil {
		return 0, err
	}
	return c.RxBytes + c.TxBytes, nil
}

// USB drivers of phones, hotspots and modems, which are metered whatever the link is named; the
// CDC drivers, which are metered unless the device is a known Ethernet dongle maker's (Python's
// usb_tether_kind, nmb/netd/interfaces.py@ad3758c:360-394; round 2 M2).
func tetherDrivers() map[string]bool {
	return map[string]bool{"rndis_host": true, "ipheth": true, "qmi_wwan": true, "cdc_mbim": true, "huawei_cdc_ncm": true, "cdc_eem": true}
}
func cdcDrivers() map[string]bool {
	return map[string]bool{"cdc_ether": true, "cdc_ncm": true, "cdc_subset": true}
}
func dongleVendors() map[string]bool {
	return map[string]bool{"0bda": true, "0b95": true, "0424": true, "2001": true, "13b1": true, "0fe6": true, "17ef": true}
}

// arphrdPPP is ARPHRD_PPP of linux/if_arp.h, the type of a PPP link.
const arphrdPPP = "512"

// Facts reads the link's class and whether it is metered from its sysfs files (D6, round 2 M2):
//   - its uevent: DEVTYPE wlan is Wi-Fi, bond a bond, wwan a modem (USB class, metered);
//   - its device's uevent (a link with a device): a tether driver is a USB link, metered; a CDC
//     driver too unless the USB device's idVendor is a dongle maker's (then wired); any other
//     driver (an Ethernet controller or dongle) is wired;
//   - a link without a device: named ppp*, 3g-* or wwan*, or of type PPP, is metered (3g-* and
//     wwan* of class USB, the others wired); anything else is wired.
//
// A link whose own uevent cannot be read has no facts.
func (l SysLinks) Facts(link string) (budget.Facts, error) {
	if !netx.ValidLink(link) {
		return budget.Facts{}, netx.ErrBadLink
	}
	dir := filepath.Join(l.Src.ClassNet, link)
	own, err := readUevent(filepath.Join(dir, "uevent"))
	if err != nil {
		return budget.Facts{}, fmt.Errorf("runner: link %s: %w", link, err)
	}
	switch own["DEVTYPE"] {
	case "wlan":
		return budget.Facts{Class: budget.ClassWifi}, nil
	case "bond":
		return budget.Facts{Class: budget.ClassLAG}, nil
	case "wwan":
		return budget.Facts{Class: budget.ClassUSB, Metered: true}, nil
	}
	if dev, err := readUevent(filepath.Join(dir, "device", "uevent")); err == nil {
		return deviceFacts(dir, dev), nil
	}
	return deviceless(link, dir), nil
}

// deviceFacts classes a link by its device's driver.
func deviceFacts(dir string, dev map[string]string) budget.Facts {
	drv := dev["DRIVER"]
	switch {
	case tetherDrivers()[drv]:
		return budget.Facts{Class: budget.ClassUSB, Metered: true}
	case cdcDrivers()[drv]:
		// The USB device is the parent of the interface the link's device link names; the path is
		// not cleaned, so ".." is the kernel's, taken after the link.
		vendor, _ := readSmall(dir + "/device/../idVendor")
		if dongleVendors()[strings.ToLower(strings.TrimSpace(vendor))] {
			return budget.Facts{Class: budget.ClassWired}
		}
		return budget.Facts{Class: budget.ClassUSB, Metered: true}
	}
	return budget.Facts{Class: budget.ClassWired}
}

// deviceless classes a link without a device. Every PPP unit is a virtual device in sysfs
// (/sys/devices/virtual/net, DEVTYPE=ppp, type 512, no device link, nothing that names a tty or
// an Ethernet parent), so the name netifd gives it is the signal (round 3 M2): pppoe-<if> and
// pppoa-<if> are a DSL or fibre line, wired and not metered (M-05 3.1.2); 3g-<if> (comgt over a
// modem's tty) and wwan* are mobile; any other PPP unit (ppp-<if> of proto ppp, a pppd's pppN)
// may be a serial or USB modem and stays metered, so the owner decides.
func deviceless(link, dir string) budget.Facts {
	switch {
	case strings.HasPrefix(link, "pppoe-"), strings.HasPrefix(link, "pppoa-"):
		return budget.Facts{Class: budget.ClassWired}
	case strings.HasPrefix(link, "3g-"), strings.HasPrefix(link, "wwan"):
		return budget.Facts{Class: budget.ClassUSB, Metered: true}
	case strings.HasPrefix(link, "ppp"):
		return budget.Facts{Class: budget.ClassWired, Metered: true}
	}
	if t, err := readSmall(filepath.Join(dir, "type")); err == nil && strings.TrimSpace(t) == arphrdPPP {
		return budget.Facts{Class: budget.ClassWired, Metered: true}
	}
	return budget.Facts{Class: budget.ClassWired}
}

// readSmall reads a small sysfs file (at most ueventLimit bytes); path is opened as it is given.
func readSmall(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- below the machine's class folder, a checked link name
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, ueventLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > ueventLimit {
		return "", errors.New("file over its limit")
	}
	return string(data), nil
}

// readUevent gives the KEY=value lines of a uevent file.
func readUevent(path string) (map[string]string, error) {
	data, err := readSmall(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(data))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			out[k] = v
		}
	}
	return out, nil
}
