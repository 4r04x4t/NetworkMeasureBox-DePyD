// Package botstat is the wire form of the read-only status verbs nmbd serves the general
// build's bot (package BOTP, slice 2): Wi-Fi, the VPN servers, the ad blocker, DynDNS and the
// drivers report. Each answer is a small fixed summary of what nmbd already gathers for the web
// page; no name of a network, no address, no key and no domain is in it. nmbd builds it
// (internal/fulld) and the bot reads it (internal/bot/nmbdctl), which holds it to Check.
package botstat

// maxRTT bounds a round trip in a summary (ms).
const maxRTT = 600000

// The verbs.
const (
	VerbWifi    = "wifi.status"
	VerbVPN     = "vpn.status"
	VerbAdblock = "adblock.status"
	VerbDyndns  = "dyndns.status"
	VerbDrivers = "drivers.status"
)

// Verbs lists the verbs (the bot's allow-list and the tests).
func Verbs() []string { return []string{VerbWifi, VerbVPN, VerbAdblock, VerbDyndns, VerbDrivers} }

// Unavailable is the state of a part whose service did not answer.
const Unavailable = "unavailable"

// Wifi is the wireless state: State is netd's (ok, none, failed, or Unavailable), Radios the wireless interfaces,
// Station netd's own station state ("" when none is wired) and FreqMHz its channel's frequency.
type Wifi struct {
	State   string `json:"state"`
	Radios  int    `json:"radios"`
	Station string `json:"station,omitempty"`
	FreqMHz int    `json:"freq_mhz,omitempty"`
	// Guest is the guest receiver's station state ("" off), GuestIso its last isolation verdict
	// and GuestRTTms its last round trip to the guest router, whole ms (0: none) (GAPS-6 item 1).
	Guest      string `json:"guest,omitempty"`
	GuestIso   string `json:"guest_iso,omitempty"`
	GuestRTTms int    `json:"guest_rtt_ms,omitempty"`
}

// Server is one VPN server: State on, off, a service's own state word or Unavailable; Port its
// port (0: not known); Peers the devices it knows.
type Server struct {
	State string `json:"state"`
	Port  int64  `json:"port,omitempty"`
	Peers int    `json:"peers"`
}

// VPN is WireGuard and OpenVPN.
type VPN struct {
	WireGuard Server `json:"wireguard"`
	OpenVPN   Server `json:"openvpn"`
}

// Adblock is the blocker state: State is the blocker's (on, off, paused, …, or Unavailable); Lists the lists on.
type Adblock struct {
	State string `json:"state"`
	Lists int    `json:"lists"`
}

// Dyndns holds whether it is on, the provider's code, the last attempt's result code and its time
// (wall seconds; 0: none yet).
type Dyndns struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider,omitempty"`
	Result   string `json:"result,omitempty"`
	LastTS   int64  `json:"last_ts,omitempty"`
}

// Drivers is the driver state: Known says whether the maintenance helper's report could be read; the counts of
// firmware files the kernel did not find and of devices no driver took.
type Drivers struct {
	Known           bool `json:"known"`
	MissingFirmware int  `json:"missing_firmware"`
	Unbound         int  `json:"unbound"`
	// Ifaces are the hardware network interfaces and their drivers (package GAPS-4).
	Ifaces []DriverIface `json:"ifaces,omitempty"`
}

// DriverIface is one interface: its name, bus, vendor:device ids and bound driver ("" none).
type DriverIface struct {
	Name   string `json:"name"`
	Bus    string `json:"bus,omitempty"`
	IDs    string `json:"ids,omitempty"`
	Driver string `json:"driver,omitempty"`
}

// MaxIfaces is the most interfaces an answer lists.
const MaxIfaces = 64

// check: every member a plain name of its form.
func (i DriverIface) check() bool {
	return plain(i.Name, 15, false) && (i.Bus == "" || plain(i.Bus, maxCode, false)) &&
		(i.IDs == "" || plain(i.IDs, 9, true)) && (i.Driver == "" || plain(i.Driver, maxCode, false))
}

// plain: 1 to n bytes of letters, digits, '_', '.', '-' (and ':' when colon).
func plain(s string, n int, colon bool) bool {
	if len(s) == 0 || len(s) > n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || (colon && c == ':')
		if !ok {
			return false
		}
	}
	return true
}

// Bounds of an answer.
const (
	maxCount = 10000
	maxPort  = 65535
	maxFreq  = 100000
	maxTS    = 1 << 40
	maxCode  = 32
)

// code: a word of [a-z0-9_-], 1 to maxCode bytes, starting with a letter.
func code(s string) bool {
	if len(s) == 0 || len(s) > maxCode || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func optCode(s string) bool  { return s == "" || code(s) }
func count(n int) bool       { return n >= 0 && n <= maxCount }
func in(n, hi int64) bool    { return n >= 0 && n <= hi }
func (s Server) check() bool { return code(s.State) && in(s.Port, maxPort) && count(s.Peers) }

// Check holds an answer to its form.
func (w Wifi) Check() bool {
	return code(w.State) && count(w.Radios) && optCode(w.Station) && in(int64(w.FreqMHz), maxFreq) &&
		optCode(w.Guest) && optCode(w.GuestIso) && in(int64(w.GuestRTTms), maxRTT)
}

// Check holds an answer to its form.
func (v VPN) Check() bool { return v.WireGuard.check() && v.OpenVPN.check() }

// Check holds an answer to its form.
func (a Adblock) Check() bool { return code(a.State) && count(a.Lists) }

// Check holds an answer to its form.
func (d Dyndns) Check() bool { return optCode(d.Provider) && optCode(d.Result) && in(d.LastTS, maxTS) }

// Check holds an answer to its form.
func (d Drivers) Check() bool {
	if !count(d.MissingFirmware) || !count(d.Unbound) || len(d.Ifaces) > MaxIfaces {
		return false
	}
	for _, i := range d.Ifaces {
		if !i.check() {
			return false
		}
	}
	return true
}
