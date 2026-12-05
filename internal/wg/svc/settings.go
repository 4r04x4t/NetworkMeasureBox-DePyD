//go:build !router

// Package svc is nmb-wg.service (brief N-13): the WireGuard server in its own process and user
// with CAP_NET_ADMIN only (brief 8, "recommended: its own process and user"). It makes and
// keeps the kernel link nmbwg0 (alias nmb:wireguard) over rtnetlink and generic netlink, keeps
// the server key and the peer register in its own 0700 folder, adds and removes peers without
// restarting the device, and confirms every change by reading the device back. It opens no
// inet socket (the kernel binds the WireGuard port), runs no program and reads no
// configuration file: nmbd reaches it over its control socket (SO_PEERCRED: nmbd and root).
//
// A client's private key is made here, put into the profile and its QR code once, and never
// kept (owner 2026-12-03: "never shown again after creation").
package svc

import (
	"encoding/json"
	"errors"
	"net/netip"

	"nmb/internal/wg/profile"
)

// Defaults of F-04a's [wireguard] section.
var (
	DefaultSubnet4 = netip.MustParsePrefix("10.8.0.1/24")
	DefaultSubnet6 = netip.MustParsePrefix("fd42:42:42::1/64")
	DefaultDNS     = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("2606:4700:4700::1111")}
)

// DefaultPort is [wireguard] port's default.
const DefaultPort = 51820

// Settings are the server's settings (the [wireguard] keys, kept in the service's own folder).
type Settings struct {
	Enabled        bool         `json:"enabled"`
	Port           uint16       `json:"port"`
	Subnet4        netip.Prefix `json:"subnet"`
	Subnet6        netip.Prefix `json:"subnet_ipv6"`
	DNS            []netip.Addr `json:"dns"`
	PublicEndpoint string       `json:"public_endpoint"`
}

// Defaults are F-04a's.
func Defaults() Settings {
	return Settings{Port: DefaultPort, Subnet4: DefaultSubnet4, Subnet6: DefaultSubnet6, DNS: DefaultDNS}
}

// ErrSettings is the error of settings that break a rule of brief N-13 section 5.
var ErrSettings = errors.New("wg: invalid settings")

var tailscale = netip.MustParsePrefix("100.64.0.0/10")

var ula = netip.MustParsePrefix("fc00::/7")

// Check applies section 5's rules.
func (s Settings) Check() error {
	if s.Port == 0 || len(s.DNS) > 4 || !subnet4OK(s.Subnet4) || (s.Subnet6.IsValid() && !subnet6OK(s.Subnet6)) {
		return ErrSettings
	}
	for _, a := range s.DNS {
		if !a.IsValid() || a.Zone() != "" {
			return ErrSettings
		}
	}
	if s.PublicEndpoint != "" {
		if _, ok := profile.ParseHostPort(s.PublicEndpoint, s.Port); !ok {
			return ErrSettings
		}
	}
	return nil
}

// subnet4OK: a private host address of a /16../30 outside the Tailscale range.
func subnet4OK(p netip.Prefix) bool {
	a := p.Addr()
	return a.Is4() && a.IsPrivate() && p.Bits() >= 16 && p.Bits() <= 30 && a != p.Masked().Addr() && !p.Overlaps(tailscale)
}

// subnet6OK: a ULA host address of a /48../120.
func subnet6OK(p netip.Prefix) bool {
	a := p.Addr()
	return a.Is6() && ula.Contains(a) && p.Bits() >= 48 && p.Bits() <= 120 && a != p.Masked().Addr()
}

// parseSettings reads the file; anything wrong is the defaults with enabled off.
func parseSettings(b []byte) Settings {
	var s Settings
	if json.Unmarshal(b, &s) != nil || s.Check() != nil {
		return Defaults()
	}
	return s
}
