// Package profile writes a WireGuard client profile (brief N-13 4.6): a closed set of keys in a
// fixed order, each value formatted here from a typed field, so the text can never carry a
// PreUp/PostUp line or anything else a client would run. The QR code is this text.
package profile

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"

	"nmb/internal/wg/wgkey"
)

// MaxLen is the largest profile (4.6 †).
const MaxLen = 1024

// Keepalive is PersistentKeepalive (rule from the Python fix 88dced8: NAT keepalive).
const Keepalive = 25

// Errors.
var (
	// ErrNoEndpoint is the error of a profile without an endpoint: never a placeholder (NF-9).
	ErrNoEndpoint = errors.New("profile: no endpoint")
	// ErrInvalid is the error of a field that cannot be written.
	ErrInvalid = errors.New("profile: invalid field")
)

// Endpoint is the server's address as the client dials it: a DNS name or an address, and a port.
type Endpoint struct {
	Host string // a DNS name, or an IPv4 or IPv6 literal without brackets
	Port uint16
}

// Input is every field of one profile.
type Input struct {
	Name       string     // name32, already validated by the caller
	PrivateKey *wgkey.Key // nil: the device brings its own key (no PrivateKey line)
	IPv4       netip.Addr
	IPv6       netip.Addr // invalid: no IPv6 address
	DNS        []netip.Addr
	ServerKey  wgkey.Key
	PSK        wgkey.Key
	Endpoint   Endpoint
}

// Write is the profile text.
func Write(in Input) ([]byte, error) {
	if in.Endpoint.Host == "" || in.Endpoint.Port == 0 {
		return nil, ErrNoEndpoint
	}
	host, ok := hostText(in.Endpoint.Host)
	if !ok || !in.valid() {
		return nil, ErrInvalid
	}
	var b strings.Builder
	b.WriteString("# NetworkMeasureBox WireGuard client " + in.Name + "\n[Interface]\n")
	if in.PrivateKey != nil {
		b.WriteString("PrivateKey = " + in.PrivateKey.Reveal() + "\n")
	}
	addr := in.IPv4.String() + "/32"
	if in.IPv6.IsValid() {
		addr += ", " + in.IPv6.String() + "/128"
	}
	b.WriteString("Address = " + addr + "\n")
	if dns, ok := dnsText(in.DNS); !ok {
		return nil, ErrInvalid
	} else if dns != "" {
		b.WriteString("DNS = " + dns + "\n")
	}
	b.WriteString("\n[Peer]\nPublicKey = " + in.ServerKey.Reveal() + "\nPresharedKey = " + in.PSK.Reveal() + "\n")
	b.WriteString("Endpoint = " + host + ":" + strconv.Itoa(int(in.Endpoint.Port)) + "\n")
	b.WriteString("AllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = " + strconv.Itoa(Keepalive) + "\n")
	if b.Len() > MaxLen {
		return nil, ErrInvalid
	}
	return []byte(b.String()), nil
}

func (in Input) valid() bool {
	return ValidName32(in.Name) && in.IPv4.Is4() && !in.ServerKey.IsZero() && !in.PSK.IsZero() &&
		(!in.IPv6.IsValid() || in.IPv6.Is6()) && len(in.DNS) <= 4
}

func dnsText(list []netip.Addr) (string, bool) {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		if !a.IsValid() || a.Zone() != "" {
			return "", false
		}
		parts = append(parts, a.Unmap().String())
	}
	return strings.Join(parts, ", "), true
}

// hostText is the host as written before ":port": an IPv6 literal in brackets.
func hostText(h string) (string, bool) {
	if a, err := netip.ParseAddr(h); err == nil {
		if a.Zone() != "" {
			return "", false
		}
		if a.Is6() && !a.Is4In6() {
			return "[" + a.String() + "]", true
		}
		return a.Unmap().String(), true
	}
	return h, ValidDNSName(h)
}

// ValidName32 is F-04e's name32: 1-32 of a-z 0-9 _ -, the first a letter or digit.
func ValidName32(s string) bool {
	if len(s) == 0 || len(s) > 32 || s[0] == '_' || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// ValidDNSName is a host name of letters, digits and hyphens in dot-separated labels of 1-63,
// at most 253 in all, no label starting or ending with a hyphen.
func ValidDNSName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(s, "."), ".") {
		if !validLabel(l) {
			return false
		}
	}
	return true
}

func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i] | 0x20
		if !(c >= 'a' && c <= 'z' || l[i] >= '0' && l[i] <= '9' || l[i] == '-') {
			return false
		}
	}
	return true
}

// ParseHostPort reads an endpoint value: "host", "host:port", "[v6]" or "[v6]:port"; a bare
// IPv6 literal is the host alone. port is used when the value has none.
func ParseHostPort(s string, port uint16) (Endpoint, bool) {
	if s == "" || len(s) > 260 {
		return Endpoint{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return Endpoint{Host: a.String(), Port: port}, a.Zone() == ""
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return Endpoint{Host: ap.Addr().String(), Port: ap.Port()}, ap.Port() != 0 && ap.Addr().Zone() == ""
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		a, err := netip.ParseAddr(s[1 : len(s)-1])
		return Endpoint{Host: a.String(), Port: port}, err == nil && a.Is6() && a.Zone() == ""
	}
	host, p, found := strings.Cut(s, ":")
	if found {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || strings.HasPrefix(p, "+") {
			return Endpoint{}, false
		}
		port = uint16(n)
	}
	return Endpoint{Host: strings.ToLower(host), Port: port}, ValidDNSName(host) && port != 0
}
