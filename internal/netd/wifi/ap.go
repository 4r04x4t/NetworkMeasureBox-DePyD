//go:build !router

package wifi

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The access point (orchestrator 2026-12-04, brief N-07c): in router mode, on the [wifi] manage
// interface, netd's own wpa_supplicant runs a network block in AP mode (mode=2) - no hostapd.
// The settings are [network] wifi_enabled, wifi_ssid, wifi_psk (a secret, sent over the control
// socket only), wifi_security, wifi_band, wifi_channel and wifi_country_code. wifi_channel_width
// and wifi_standard take "auto" only: wpa_supplicant's AP mode picks them itself.

// KeysAP are the [network] keys of the access point.
var KeysAP = []string{"wifi_enabled", "wifi_ssid", "wifi_psk", "wifi_security", "wifi_band", "wifi_channel", "wifi_channel_width", "wifi_standard"}

// AP is the checked access point.
type AP struct {
	SSID     string
	PSK      Secret
	Security string // wpa2, wpa3, mixed, open
	FreqMHz  int
}

// The default channels of "auto".
const (
	autoChannel24 = 6
	autoChannel5  = 36
)

// loadAP reads the access point from the [network] values (already schema-checked by get);
// nil when it is off or has no network name.
func loadAP(read func(string) string) (*AP, error) {
	if read("wifi_enabled") != "true" || read("wifi_ssid") == "" {
		return nil, nil
	}
	a := &AP{SSID: read("wifi_ssid"), PSK: Secret(read("wifi_psk")), Security: read("wifi_security")}
	if w, s := read("wifi_channel_width"), read("wifi_standard"); (w != "" && w != "auto") || (s != "" && s != "auto") {
		return nil, errors.New("network.wifi_channel_width and wifi_standard: only auto is built")
	}
	ch, _ := strconv.Atoi(read("wifi_channel"))
	f, err := freq(read("wifi_band"), ch)
	if err != nil {
		return nil, err
	}
	a.FreqMHz = f
	return a, a.check()
}

// freq is the channel's centre frequency (IEEE 802.11 channel numbering).
func freq(band string, ch int) (int, error) {
	switch {
	case band == "6ghz":
		return 0, errors.New("network.wifi_band: 6 GHz is not built for the access point")
	case band == "5ghz" || (band == "auto" && ch >= 32):
		if ch == 0 {
			ch = autoChannel5
		}
		if ch < 32 || ch > 177 {
			return 0, errors.New("network.wifi_channel: not a 5 GHz channel")
		}
		return 5000 + 5*ch, nil
	}
	if ch == 0 {
		ch = autoChannel24
	}
	switch {
	case ch >= 1 && ch <= 13:
		return 2407 + 5*ch, nil
	case ch == 14:
		return 2484, nil
	}
	return 0, errors.New("network.wifi_channel: not a 2.4 GHz channel")
}

func (a *AP) check() error {
	pass := string(a.PSK)
	switch {
	case len(a.SSID) > 32 || strings.ContainsFunc(a.SSID, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return errors.New("network.wifi_ssid: longer than 32 bytes or a control character")
	case a.Security == "open" && pass != "":
		return errors.New("network.wifi_psk: an open access point takes no passphrase")
	case a.Security != "open" && (pass == "" || !passOK(pass)):
		return errors.New("network.wifi_psk: not 8 to 63 printable characters or 64 hex digits")
	case (a.Security == "wpa3" || a.Security == "mixed") && len(pass) == 64 && isHex(pass):
		return errors.New("network.wifi_psk: WPA3 needs a passphrase, not a 64-digit key")
	}
	return nil
}

// apCommands are the control commands of the AP's network block id.
func (a *AP) apCommands(id string) []string {
	set := func(k, v string) string { return "SET_NETWORK " + id + " " + k + " " + v }
	cmds := []string{set("mode", "2"), set("frequency", strconv.Itoa(a.FreqMHz)), set("ssid", hexSSID(a.SSID))}
	pass := string(a.PSK)
	psk := quote(pass)
	if len(pass) == 64 && isHex(pass) {
		psk = pass
	}
	rsn := []string{set("proto", "RSN"), set("pairwise", "CCMP"), set("group", "CCMP")}
	switch a.Security {
	case "open":
		cmds = append(cmds, set("key_mgmt", "NONE"))
	case "wpa3":
		cmds = append(append(cmds, set("key_mgmt", "SAE"), set("sae_password", psk), set("ieee80211w", "2")), rsn...)
	case "mixed":
		cmds = append(append(cmds, set("key_mgmt", "WPA-PSK SAE"), set("psk", psk), set("sae_password", psk), set("ieee80211w", "1")), rsn...)
	default: // wpa2
		cmds = append(append(cmds, set("key_mgmt", "WPA-PSK"), set("psk", psk), set("ieee80211w", "1")), rsn...)
	}
	return append(cmds, "SELECT_NETWORK "+id)
}

// sum is the AP's part of the plan's sum.
func (a *AP) sum() string {
	if a == nil {
		return "-"
	}
	return fmt.Sprint(a.SSID, "\x00", string(a.PSK), "\x00", a.Security, "\x00", a.FreqMHz)
}
