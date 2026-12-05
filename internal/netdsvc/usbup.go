//go:build !router

package netdsvc

import (
	"slices"
	"strings"

	"nmb/internal/netd/usbwan"
	"nmb/platform/linux/rtnl"
)

// The USB uplink (package USBUP; Python's netd/usb_uplink.py and modes.py check_usb_wan): a
// phone shared over USB or a 4G stick in NCM/ECM mode, found by its driver through sysfs
// (usbwan). netd looks at the links on every netlink event, so a device plugged in or out shows
// at once. With usb_uplink.enabled the picked link is router mode's WAN: as a backup only when
// auto mode found no router on the cable (Python), or before the cable with priority preferred.
// The settings are the web's timed ones (net.set, 300 s, then undone).

// ClassNet is the kernel's network class folder.
const ClassNet = "/sys/class/net"

// USBView is the USB uplink in the status.
type USBView struct {
	Enabled  bool               `json:"enabled"`
	Priority string             `json:"priority,omitempty"`
	State    string             `json:"state"` // off, no_device, no_carrier, ready, wan, config_invalid
	Link     string             `json:"link,omitempty"`
	Links    []usbwan.Candidate `json:"links"`
}

// USB states.
const (
	USBOff       = "off"
	USBNoDevice  = "no_device"
	USBNoCarrier = "no_carrier"
	USBReady     = "ready" // picked, not router mode's WAN now
	USBWAN       = "wan"   // router mode's WAN
	USBInvalid   = "config_invalid"
)

// WithUSB gives the mode part the sysfs class folder of the USB uplink ("": none is found).
func (m *ModeCtl) WithUSB(classNet string) *ModeCtl {
	m.classNet = classNet
	return m
}

// usbCandidates are the snapshot's links with an allow-listed USB driver, in name order.
func (m *ModeCtl) usbCandidates(s *rtnl.Snapshot) []usbwan.Candidate {
	out := []usbwan.Candidate{}
	if m.classNet == "" || s == nil {
		return out
	}
	for _, l := range s.Links {
		if drv := usbwan.Driver(m.classNet, l.Name); drv != "" {
			out = append(out, usbwan.Candidate{Link: l.Name, Driver: drv, Carrier: l.Carrier})
		}
	}
	slices.SortFunc(out, func(a, b usbwan.Candidate) int { return strings.Compare(a.Link, b.Link) })
	return out
}

// usbConfig is the USB uplink settings (root's file with the web's values).
func (m *ModeCtl) usbConfig() (usbwan.Config, error) {
	if m.net == nil {
		return usbwan.Config{}, nil
	}
	raw, _, err := netValues(m.net.root, m.net.store, usbwan.Keys)
	if err != nil {
		return usbwan.Config{}, err
	}
	return usbwan.Load(raw)
}

// usbPick is the USB uplink to use with its priority ("": none).
func (m *ModeCtl) usbPick(s *rtnl.Snapshot) (link, priority string) {
	c, err := m.usbConfig()
	if err != nil {
		return "", ""
	}
	x, ok := usbwan.Pick(c, m.usbCandidates(s))
	if !ok {
		return "", ""
	}
	return x.Link, c.Priority
}

// usbView is the status part.
func (m *ModeCtl) usbView(s *rtnl.Snapshot) *USBView {
	if m.classNet == "" {
		return nil
	}
	v := &USBView{Links: m.usbCandidates(s)}
	c, err := m.usbConfig()
	if err != nil {
		v.State = USBInvalid
		return v
	}
	v.Enabled, v.Priority = c.Enabled, c.Priority
	x, ok := usbwan.Pick(c, v.Links)
	switch {
	case !c.Enabled:
		v.State = USBOff
	case ok && m.ap.cur != nil && m.ap.cur.WAN == x.Link:
		v.State, v.Link = USBWAN, x.Link
	case ok:
		v.State, v.Link = USBReady, x.Link
	case len(v.Links) == 0:
		v.State = USBNoDevice
	default:
		v.State = USBNoCarrier
	}
	return v
}

// isUSBLink: link is a USB uplink by its driver (no class folder: by Python's usb* name).
func (m *ModeCtl) isUSBLink(name string) bool {
	if m.classNet == "" {
		return isUSB(name)
	}
	return usbwan.Driver(m.classNet, name) != ""
}

// wiredPorts are the physical Ethernet links without the USB uplinks.
func (m *ModeCtl) wiredPorts(s *rtnl.Snapshot) []string {
	return slices.DeleteFunc(wiredPorts(s), m.isUSBLink)
}
