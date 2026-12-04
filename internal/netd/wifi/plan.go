//go:build !router

// Package wifi is nmb-netd's Wi-Fi station (brief N-07): on the one interface the owner names in
// [wifi] manage, netd runs its own wpa_supplicant and drives it over its control socket (no
// wpa_cli, REQ-RM-0096, REQ-RM-1436). It joins one WPA2/WPA3-Personal (or open) network,
// triggers scans, disconnects and sets the regulatory domain. It never touches an interface that
// another network manager holds (netplan, NetworkManager or another wpa_supplicant).
//
// The passphrase comes from root's settings file ([wifi_uplink] password, a secret) and goes to
// wpa_supplicant only over the control socket; it is in no file, no argument and no log line.
package wifi

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// The settings this package reads, by section.
var (
	KeysWifi    = []string{"manage"}
	KeysUplink  = []string{"enabled", "ssid", "password", "hidden"}
	KeysNetwork = append([]string{"wifi_country_code"}, KeysAP...)
)

// Plan is the checked Wi-Fi plan.
type Plan struct {
	Manage  string // the interface; "" none
	Enabled bool   // connect when netd starts and after a settings change
	SSID    string // 1..32 bytes; "" none
	Pass    Secret // 8..63 printable ASCII characters, 64 hex digits, or "" (open network)
	Hidden  bool
	Country string // "" leave the kernel's domain; "00" world; else two capital letters
	// AP is the access point's plan (ap.go); the caller keeps it only while router mode runs.
	// With an AP the interface serves it, not the uplink network.
	AP    *AP
	APErr string // the access point's values do not pass their checks (the AP stays off)
	Sum   [32]byte
}

// Secret is printed as "set" or "unset" only.
type Secret string

// String is the printed form.
func (s Secret) String() string {
	if s == "" {
		return "unset"
	}
	return "set"
}

// GoString is the %#v form.
func (s Secret) GoString() string { return s.String() }

// Load checks the raw values of the three sections; absent keys take their defaults.
func Load(wifiSec, uplink, network map[string]string) (Plan, error) {
	t := schema.Load()
	get := func(sec string, raw map[string]string, k string) (string, error) { return checked(t, sec, raw, k) }
	var p Plan
	var errs []error
	read := func(sec string, raw map[string]string, k string) string {
		v, err := get(sec, raw, k)
		errs = append(errs, err)
		return v
	}
	p.Manage = read("wifi", wifiSec, "manage")
	p.Enabled = read("wifi_uplink", uplink, "enabled") == "true"
	p.SSID = read("wifi_uplink", uplink, "ssid")
	p.Pass = Secret(read("wifi_uplink", uplink, "password"))
	p.Hidden = read("wifi_uplink", uplink, "hidden") == "true"
	p.Country = country(read("network", network, "wifi_country_code"))
	var apErrs []error
	ap, err := loadAP(func(k string) string {
		v, e := get("network", network, k)
		apErrs = append(apErrs, e)
		return v
	})
	if err = errors.Join(append(apErrs, err)...); err != nil {
		p.APErr, ap = "ap_plan_invalid", nil // the uplink station is not held back by the access point's values
	}
	p.AP = ap
	if err := errors.Join(errs...); err != nil {
		return Plan{}, err
	}
	if err := p.check(); err != nil {
		return Plan{}, err
	}
	p.Sum = sha256.Sum256([]byte(strings.Join([]string{p.Manage, fmt.Sprint(p.Enabled), p.SSID, string(p.Pass),
		fmt.Sprint(p.Hidden), p.Country, p.AP.sum()}, "\x00")))
	return p, nil
}

// checked is key sec.k's value from raw (its default when absent), checked against the spec.
func checked(t *schema.Table, sec string, raw map[string]string, k string) (string, error) {
	key, ok := t.Lookup(sec + "." + k)
	if !ok {
		return "", fmt.Errorf("%s.%s: not in the spec", sec, k)
	}
	text, found := raw[k]
	if !found {
		text, _ = key.Effective()
	}
	if text == "" {
		return "", nil
	}
	res := value.Check(key, text)
	if !res.OK {
		return "", fmt.Errorf("%s.%s: invalid", sec, k)
	}
	return res.Text, nil
}

func country(v string) string {
	if strings.EqualFold(v, "auto") {
		return ""
	}
	return strings.ToUpper(v)
}

// check applies wpa_supplicant's own limits, so nothing it would refuse is sent.
func (p Plan) check() error {
	switch {
	case len(p.SSID) > 32:
		return errors.New("wifi_uplink.ssid: longer than 32 bytes")
	case !passOK(string(p.Pass)):
		return errors.New("wifi_uplink.password: not 8 to 63 printable characters or 64 hex digits")
	case p.Country != "" && p.Country != "00" && !twoLetters(p.Country):
		return errors.New("network.wifi_country_code: not two letters")
	}
	for i := 0; i < len(p.SSID); i++ {
		if p.SSID[i] < 0x20 || p.SSID[i] == 0x7f {
			return errors.New("wifi_uplink.ssid: a control character")
		}
	}
	return nil
}

func passOK(s string) bool {
	if s == "" {
		return true
	}
	if len(s) == 64 && isHex(s) {
		return true
	}
	if len(s) < 8 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func twoLetters(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}
