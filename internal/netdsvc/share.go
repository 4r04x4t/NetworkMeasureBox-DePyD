//go:build !router

package netdsvc

import (
	"context"
	"errors"
	"net/netip"
	"slices"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/netd/usbwan"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// The Wi-Fi share (package USBUP part 2; Python's netd/wifi_share.py, /api/wifi-share/{status,
// save}): with wifi_share.enabled the box shares its Wi-Fi client uplink with a wired port and
// its access point. It is router mode with the Wi-Fi client link as the WAN: the firewall's NAT,
// forward guard and WAN guard, the LAN plan's address and DHCP service, all as router mode
// builds them; the Wi-Fi link's own address and route stay the station's (no WAN client is
// started on it and its MAC is never changed). Off by default; the settings are the web's
// timed ones (300 s, then undone, which ends the share). network.mode auto or router decides
// the mode itself, so the share waits (mode_owned). A wired port with its own default route
// (another router on the cable) is never served (own_internet). As in Python, the upstream is
// the Wi-Fi uplink when it is up, else the USB uplink (usb_uplink.enabled, a picked link with
// carrier; router mode runs its WAN client on it), and the shared port gets its own address
// wifi_share.address (default 192.168.77.1/24) with Python's DHCP range (package GAPS-LAST).

// ShareKeys are the web's keys of the Wi-Fi share.
var ShareKeys = []string{"wifi_share.enabled", "wifi_share.lan_interface", "wifi_share.address"}

// Share states.
const (
	ShareOff         = "off"
	ShareModeOwned   = "mode_owned"
	ShareNoWiFi      = "no_wifi"
	ShareNoPort      = "no_port"
	ShareOwnInternet = "own_internet"
	ShareActive      = "active"
	ShareFailed      = "failed"
	ShareInvalid     = "config_invalid"

	UpstreamWiFi = "wifi"
	UpstreamUSB  = "usb"
	keyShareAddr = "wifi_share.address"
)

// ShareView is the Wi-Fi share in the status.
type ShareView struct {
	Enabled  bool   `json:"enabled"`
	State    string `json:"state"`
	WiFi     string `json:"wifi,omitempty"`     // the upstream link (Python's name, also for USB)
	Upstream string `json:"upstream,omitempty"` // wifi or usb
	LAN      string `json:"lan,omitempty"`
	Code     string `json:"code,omitempty"` // the last switch's refusal
}

type shareConf struct {
	enabled bool
	lan     string // "": the first free wired port
	addr    netip.Prefix
}

// shareConfig reads and checks wifi_share.*.
func (m *ModeCtl) shareConfig() (shareConf, bool) {
	if m.net == nil {
		return shareConf{}, true
	}
	raw, _, err := netValues(m.net.root, m.net.store, ShareKeys)
	if err != nil {
		return shareConf{}, false
	}
	t := schema.Load()
	for _, k := range ShareKeys {
		key, found := t.Lookup(k)
		if v, set := raw[k]; found && set && v != "" && !value.Check(key, v).OK {
			return shareConf{}, false
		}
	}
	text := raw[keyShareAddr]
	if key, found := t.Lookup(keyShareAddr); found && text == "" {
		text, _ = key.Effective()
	}
	addr, err := netip.ParsePrefix(text)
	if err != nil {
		return shareConf{}, false
	}
	return shareConf{enabled: raw["wifi_share.enabled"] == "true", lan: raw["wifi_share.lan_interface"], addr: addr}, true
}

// lanPlan is router mode's LAN: the share's own address and range while router mode is the
// share's (network.mode standalone or manual), else the [network] plan.
func (m *ModeCtl) lanPlan() (lan.Config, error) {
	base, err := m.basePlan()
	if !m.shareLAN || m.choice() == ChoiceAuto || m.choice() == ChoiceRouter {
		return base, err
	}
	c, ok := m.shareConfig()
	if err != nil || !ok {
		return lan.Config{}, errors.New(mode.CodeInvalid)
	}
	return lan.SharePlan(c.addr, base.Lease)
}

// isWiFiLink: name is a Wi-Fi link (its sysfs DEVTYPE; without a class folder its wl* name).
func (m *ModeCtl) isWiFiLink(name string) bool {
	if m.classNet == "" {
		return isWireless(name)
	}
	return usbwan.Wireless(m.classNet, name)
}

// shareOwned: router mode runs over a Wi-Fi WAN, or the share built it over USB.
func (m *ModeCtl) shareOwned() bool {
	return m.sw.Active() == link.ModeRouter && m.ap.cur != nil && (m.isWiFiLink(m.ap.cur.WAN) || m.shareLAN)
}

// shareTarget is the share's links, or why there are none.
func (m *ModeCtl) shareTarget(s *rtnl.Snapshot) ShareView {
	c, ok := m.shareConfig()
	switch {
	case !ok:
		return ShareView{State: ShareInvalid}
	case !c.enabled:
		return ShareView{State: ShareOff}
	case m.choice() == ChoiceAuto || m.choice() == ChoiceRouter:
		return ShareView{Enabled: true, State: ShareModeOwned}
	}
	v := ShareView{Enabled: true, WiFi: m.wifiUplink(s), Upstream: UpstreamWiFi}
	if v.WiFi == "" {
		v.WiFi, _ = m.usbPick(s)
		v.Upstream = UpstreamUSB
	}
	if v.WiFi == "" {
		return ShareView{Enabled: true, State: ShareNoWiFi}
	}
	v.LAN = m.sharePort(s, c.lan, v.WiFi)
	switch {
	case v.LAN == "":
		v.State = ShareNoPort
	case !m.shareOwned() && defaultThrough(s, linkIndex(s, v.LAN)):
		v.State = ShareOwnInternet
	default:
		v.State = ShareActive
	}
	return v
}

// wifiUplink is the first Wi-Fi link with an IPv4 address and a default route through it.
func (m *ModeCtl) wifiUplink(s *rtnl.Snapshot) string {
	var names []string
	for idx, l := range s.Links {
		if m.isWiFiLink(l.Name) && wanAddr(s, idx).IsValid() && defaultThrough(s, idx) {
			names = append(names, l.Name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// sharePort is the named wired port, else the first wired port ("": none fits).
func (m *ModeCtl) sharePort(s *rtnl.Snapshot, named, wifi string) string {
	ports := slices.DeleteFunc(m.wiredPorts(s), m.isWiFiLink)
	if named != "" {
		if named != wifi && slices.Contains(ports, named) {
			return named
		}
		return ""
	}
	if len(ports) == 0 {
		return ""
	}
	return ports[0]
}

// shareEvery is how often the mode tick looks at the share.
const shareEvery = AutoEvery

// shareTick runs shareSync every shareEvery and reports whether share state changed.
func (m *ModeCtl) shareTick(ctx context.Context, now clock.Mono) bool {
	if m.shareTicked && now.Sub(m.shareLast) < shareEvery {
		return false
	}
	m.shareTicked, m.shareLast = true, now
	before := m.share.State
	m.shareSync(ctx)
	return m.share.State != before
}

// shareSync starts, keeps or ends the share (the mode tick and every settings change).
func (m *ModeCtl) shareSync(ctx context.Context) {
	if m.ap.k == nil || m.sw.Status(clock.Mono{}).Pending != nil {
		return
	}
	s := m.ap.k.Current()
	if s == nil {
		return
	}
	v := m.shareTarget(s)
	owned := m.shareOwned()
	built := owned && m.share.State == ShareActive // router mode is the share's, not the owner's
	v = m.shareApply(ctx, v, built)
	if (m.share.State == ShareActive) != (v.State == ShareActive) {
		m.share = v
		m.save() // the state file says whether router mode is the share's
	}
	m.share = v
}

// shareApply enters, keeps or leaves router mode for the target v; built is router mode the
// share's own.
func (m *ModeCtl) shareApply(ctx context.Context, v ShareView, built bool) ShareView {
	switch {
	case v.State == ShareActive && built && m.ap.cur.WAN == v.WiFi && m.ap.cur.LAN == v.LAN:
	case v.State == ShareActive && (built || m.sw.Active() == link.ModeStandalone):
		v.Code = m.shareEnter(ctx, &firewall.RouterLinks{WAN: v.WiFi, LAN: v.LAN})
		if v.Code != "" {
			v.State = ShareFailed
		}
	case v.State == ShareActive:
		v.State = ShareModeOwned // router mode of the owner's own links runs
	case built:
		v.Code = m.sw.Enter(ctx, link.ModeStandalone, mode.ReasonSetting)
		m.shareLAN = m.sw.Active() == link.ModeRouter
	}
	return v
}

// shareEnter builds router mode over rl (again when it runs over other links).
func (m *ModeCtl) shareEnter(ctx context.Context, rl *firewall.RouterLinks) string {
	m.ap.next = rl
	m.shareLAN = true
	defer func() { m.ap.next = nil; m.shareLAN = m.sw.Active() == link.ModeRouter }()
	if m.sw.Active() == link.ModeRouter {
		if err := m.ap.Apply(ctx, link.ModeRouter); err != nil {
			return err.Error()
		}
		return ""
	}
	return m.sw.Enter(ctx, link.ModeRouter, mode.ReasonSetting)
}

// shareView is the status part (nil: no Wi-Fi share in this netd).
func (m *ModeCtl) shareView() *ShareView {
	if m.net == nil {
		return nil
	}
	v := m.share
	if v.State == "" {
		v.State = ShareOff
	}
	return &v
}
