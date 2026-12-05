//go:build !router

package wifi

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/config/schema"
)

// The guest receiver (package GAPS-6 item 1, Python netd/guest_wifi.py): the box stays on its
// wired LAN and at the same time joins the owner's upstream guest Wi-Fi as a client on a second
// interface, so the guest subnet can be probed, explored and captured. It is never an access
// point. Its plan comes from [guest_wifi]; the passphrase is a secret (Secret) like the uplink's.

// KeysGuest are the [guest_wifi] keys the receiver reads.
var KeysGuest = []string{"enabled", "interface", "ssid", "password", "security", "metric"}

// The reasons a guest plan holds the receiver off (GuestPlan.Off).
const (
	GuestOffDisabled = "disabled"      // guest_wifi.enabled is false
	GuestOffNoRadio  = "no_radio"      // no wireless interface to use
	GuestOffInUse    = "radio_in_use"  // the interface is [wifi] manage's (uplink or access point)
	GuestOffNoSSID   = "no_network"    // enabled without a network name (a join may still name one)
	guestMetricDflt  = 600             // below the wired uplink's preference (N-01 RoutePolicy)
	sysNet           = "sys/class/net" // where the wireless interfaces are listed
)

// GuestPlan is the checked receiver plan: Station is the plan its wpa_supplicant runs (never an
// access point), Metric the default route's metric on the guest link.
type GuestPlan struct {
	Station  Plan
	Metric   uint32
	Security string // auto, open, wpa2, wpa3
	Off      string // "" runs; else why the receiver stays off (GuestOff*)
}

// LoadGuest checks [guest_wifi] and the regulatory domain of [network]. uplinkIface is the
// [wifi] manage interface (the uplink station or the access point): the receiver never takes it.
// An empty interface is detected: the first wireless interface of sys that is not uplinkIface.
func LoadGuest(guest, network map[string]string, uplinkIface string, sys fs.FS) (GuestPlan, error) {
	t := schema.Load()
	var errs []error
	read := func(sec string, raw map[string]string, k string) string {
		v, err := checked(t, sec, raw, k)
		errs = append(errs, err)
		return v
	}
	enabled := read("guest_wifi", guest, "enabled") == "true"
	iface := read("guest_wifi", guest, "interface")
	p := GuestPlan{Security: read("guest_wifi", guest, "security")}
	p.Station.SSID = read("guest_wifi", guest, "ssid")
	p.Station.Pass = Secret(read("guest_wifi", guest, "password"))
	p.Station.Country = country(read("network", network, "wifi_country_code"))
	m, _ := strconv.ParseUint(read("guest_wifi", guest, "metric"), 10, 32)
	if err := errors.Join(errs...); err != nil {
		return GuestPlan{}, err
	}
	p.Metric = uint32(m)
	if p.Metric == 0 {
		p.Metric = guestMetricDflt
	}
	if p.Security == "open" {
		p.Station.Pass = ""
	}
	p.Station.Sec = p.Security
	if err := p.Station.check(); err != nil {
		return GuestPlan{}, err
	}
	if iface == "" {
		iface = detectRadio(sys, uplinkIface)
	}
	switch {
	case !enabled:
		p.Off = GuestOffDisabled
	case iface == "":
		p.Off = GuestOffNoRadio
	case iface == uplinkIface:
		p.Off = GuestOffInUse
	default:
		p.Station.Manage, p.Station.Enabled = iface, p.Station.SSID != ""
	}
	p.sum()
	return p, nil
}

// WithNetwork is the plan joining n (the network last joined on the page) instead of the
// settings' one; n passed Network.Check.
func (g GuestPlan) WithNetwork(n Network) GuestPlan {
	g.Station.SSID, g.Station.Pass, g.Station.Hidden = n.SSID, n.Pass, n.Hidden
	if n.Sec == "" {
		n.Sec = g.Security
	}
	g.Station.Sec = n.Sec
	g.Station.Enabled = g.Station.Manage != ""
	g.sum()
	return g
}

func (g *GuestPlan) sum() {
	p := g.Station
	g.Station.Sum = sha256.Sum256([]byte(strings.Join([]string{p.Manage, fmt.Sprint(p.Enabled), p.SSID, string(p.Pass),
		fmt.Sprint(p.Hidden), p.Sec, p.Country, fmt.Sprint(g.Metric)}, "\x00")))
}

// Network is n with the plan's key management when n names none (a join on the page).
func (g GuestPlan) Network(n Network) Network {
	if n.Sec == "" {
		n.Sec = g.Security
	}
	return n
}

// Iface is the interface the receiver uses ("" while off).
func (g GuestPlan) Iface() string { return g.Station.Manage }

// detectRadio is the first wireless interface (it has a wireless folder) other than skip.
func detectRadio(sys fs.FS, skip string) string {
	if sys == nil {
		return ""
	}
	ents, err := fs.ReadDir(sys, sysNet)
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if n == skip || !ifnameOK(n) {
			continue
		}
		if _, err := fs.Stat(sys, sysNet+"/"+n+"/wireless"); err == nil {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// ifnameOK is a kernel interface name (1..15 bytes, no slash or space).
func ifnameOK(n string) bool {
	return n != "" && len(n) <= 15 && !strings.ContainsAny(n, "/ \t\n:")
}
