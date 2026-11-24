package runner

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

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

// Bytes is rx_bytes + tx_bytes of the link (netx.LinkCounters).
func (l SysLinks) Bytes(link string) (uint64, error) {
	c, err := netx.LinkCounters(l.Src, link)
	if err != nil {
		return 0, err
	}
	return c.RxBytes + c.TxBytes, nil
}

// Class reads the link's class from its uevent files (D6): DEVTYPE wlan is Wi-Fi, bond is a
// bond, a device whose DEVTYPE is usb_interface is a USB link, anything else is wired. A link
// without a readable uevent has no class.
func (l SysLinks) Class(link string) (budget.Class, error) {
	if !netx.ValidLink(link) {
		return "", netx.ErrBadLink
	}
	dir := filepath.Join(l.Src.ClassNet, link)
	own, err := readUevent(filepath.Join(dir, "uevent"))
	if err != nil {
		return "", fmt.Errorf("runner: link %s: %w", link, err)
	}
	switch own {
	case "wlan":
		return budget.ClassWifi, nil
	case "bond":
		return budget.ClassLAG, nil
	}
	// A link without a device (a bridge, a VLAN, PPP) has no device/uevent: not USB.
	if dev, err := readUevent(filepath.Join(dir, "device", "uevent")); err == nil && dev == "usb_interface" {
		return budget.ClassUSB, nil
	}
	return budget.ClassWired, nil
}

// readUevent gives the DEVTYPE of a uevent file ("" when it has none).
func readUevent(path string) (string, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, ueventLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > ueventLimit {
		return "", errors.New("uevent over its limit")
	}
	return devType(data), nil
}

// devType is the value of the DEVTYPE= line.
func devType(data []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := bytes.CutPrefix(sc.Bytes(), []byte("DEVTYPE=")); ok {
			return string(v)
		}
	}
	return ""
}
