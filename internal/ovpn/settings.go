//go:build !router

package ovpn

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
)

// Defaults of F-04a 3.5.18 [openvpn] (REQ-RE-0119, REQ-RE-0120).
const (
	DefaultPort  = 1194
	DefaultProto = "udp"
	maxDNS       = 4
	maxHost      = 253
)

// Settings are the [openvpn] keys, typed.
type Settings struct {
	Enabled        bool         `json:"enabled"`
	Proto          string       `json:"proto"`       // udp or tcp
	Port           uint16       `json:"port"`        // the WAN port
	Subnet4        netip.Prefix `json:"subnet"`      // a private /24 (Python's implied size)
	Subnet6        netip.Prefix `json:"subnet_ipv6"` // ULA /48../120 or none
	DNS            []netip.Addr `json:"dns"`         // pushed when the box's forwarder does not serve
	PublicEndpoint string       `json:"public_endpoint"`
	LANAccess      bool         `json:"lan_access"` // clients may reach the LAN (owner Q5: off)
}

// Defaults are F-04a's.
func Defaults() Settings {
	return Settings{Proto: DefaultProto, Port: DefaultPort,
		Subnet4: netip.MustParsePrefix("10.9.0.0/24"), Subnet6: netip.MustParsePrefix("fd42:42:43::/64"),
		DNS: []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("2606:4700:4700::1111")}}
}

// ErrSettings is the error of settings that break a rule of F-04a 3.5.18.
var ErrSettings = errors.New("ovpn: invalid settings")

var (
	ula       = netip.MustParsePrefix("fc00::/7")
	tailscale = netip.MustParsePrefix("100.64.0.0/10")
)

// Check applies the rules; every value the config writer takes passes here first.
func (s Settings) Check() error {
	ok := (s.Proto == "udp" || s.Proto == "tcp") && s.Port != 0 && len(s.DNS) <= maxDNS &&
		subnet4OK(s.Subnet4) && (!s.Subnet6.IsValid() || subnet6OK(s.Subnet6))
	for _, a := range s.DNS {
		ok = ok && a.IsValid() && a.Zone() == "" && !a.Is4In6()
	}
	if s.PublicEndpoint != "" {
		_, _, eok := ParseEndpoint(s.PublicEndpoint, s.Port)
		ok = ok && eok
	}
	if !ok {
		return ErrSettings
	}
	return nil
}

// subnet4OK: a private IPv4 network address with prefix 24 outside the Tailscale range.
func subnet4OK(p netip.Prefix) bool {
	a := p.Addr()
	return a.Is4() && a.IsPrivate() && p.Bits() == 24 && a == p.Masked().Addr() && !p.Overlaps(tailscale)
}

// subnet6OK: a ULA network of /48../120 (OpenVPN's server-ipv6 takes the network).
func subnet6OK(p netip.Prefix) bool {
	a := p.Addr()
	return a.Is6() && !a.Is4In6() && a.Zone() == "" && ula.Contains(a) && p.Bits() >= 48 && p.Bits() <= 120
}

// ParseEndpoint reads host or host:port (an IPv6 literal in brackets with a port). The host is
// an address or a DNS name of letters, digits, hyphens and dots; nothing else reaches a profile.
func ParseEndpoint(s string, defPort uint16) (string, uint16, bool) {
	host, port := s, defPort
	if h, p, err := net.SplitHostPort(s); err == nil {
		n, perr := strconv.ParseUint(p, 10, 16)
		if perr != nil || n == 0 {
			return "", 0, false
		}
		host, port = h, uint16(n)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.String(), port, a.Zone() == "" && !a.IsUnspecified()
	}
	return host, port, hostName(host)
}

func hostName(h string) bool {
	if h == "" || len(h) > maxHost || h[0] == '.' || h[0] == '-' || h[len(h)-1] == '-' {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c == '.' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}
