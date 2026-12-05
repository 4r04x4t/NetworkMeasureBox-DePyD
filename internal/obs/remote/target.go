// Package remote is the remote sink of the structured log and the audit path of maintenance mode
// (F-04c 3.6.5, 3.8.3; brief C-03 3.5.5, 3.5.7): RFC 5424 messages over UDP (RFC 5426), TCP with
// octet counting (RFC 6587) or TLS (RFC 5425), a bounded log queue that never blocks the caller,
// and a separate audit queue that never drops a record, sends in seq order, resends after a
// reconnect and confirms each delivery. The target is configuration ([logging] remote_target),
// never built in (QB 8); nothing here listens.
package remote

import (
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Transports of a target.
const (
	KindOff       = ""
	KindCollector = "collector"
	KindUDP       = "udp"
	KindTCP       = "tcp"
	KindTLS       = "tls"
)

// Default ports (brief 3.5.5, O-F04-158): 514 for UDP (RFC 5426) and plain TCP (RFC 6587 assigns
// none; 514/tcp is the common receivers' convention), 6514 for TLS (RFC 5425).
const (
	PortUDP = 514
	PortTCP = 514
	PortTLS = 6514
)

// targetMax is the longest remote_target (F-04a 3.5.14).
const targetMax = 300

// Target is a parsed remote_target.
type Target struct {
	Kind string
	Host string // a DNS name or an IP literal without brackets
	Port int
	IP   bool // Host is an IP literal
}

// ErrTarget is the answer for a target C-01's form check let through but this sink cannot use
// (status target_invalid, one warn line).
var ErrTarget = errors.New("remote: invalid remote_target")

// ParseTarget reads [logging] remote_target: "" (off), collector, or syslog+udp://, syslog+tcp://,
// syslog+tls:// with a hostport (host or host:port, an IPv6 literal in brackets). No user, path,
// query or fragment; at most 300 bytes.
func ParseTarget(s string) (Target, error) {
	if s == "" {
		return Target{}, nil
	}
	if s == KindCollector {
		return Target{Kind: KindCollector}, nil
	}
	if len(s) > targetMax {
		return Target{}, ErrTarget
	}
	schemes := map[string]struct {
		kind string
		port int
	}{"syslog+udp://": {KindUDP, PortUDP}, "syslog+tcp://": {KindTCP, PortTCP}, "syslog+tls://": {KindTLS, PortTLS}}
	for prefix, d := range schemes {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			host, port, isIP, err := hostPort(rest, d.port)
			if err != nil {
				return Target{}, err
			}
			return Target{Kind: d.kind, Host: host, Port: port, IP: isIP}, nil
		}
	}
	return Target{}, ErrTarget
}

// hostPort reads host, host:port, [v6] or [v6]:port.
func hostPort(s string, defPort int) (string, int, bool, error) {
	host, portText, bracketed, err := splitHostPort(s)
	if err != nil {
		return "", 0, false, err
	}
	port := defPort
	if portText != "" {
		if port, err = portOf(portText); err != nil {
			return "", 0, false, err
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" || a.Is6() != bracketed {
			return "", 0, false, ErrTarget
		}
		return a.String(), port, true, nil
	}
	if bracketed || !dnsName(host) {
		return "", 0, false, ErrTarget
	}
	return strings.ToLower(host), port, false, nil
}

// splitHostPort splits off the port: "[v6]:p", "[v6]", "h:p", "h". A trailing colon without a
// port is refused.
func splitHostPort(s string) (host, port string, bracketed bool, err error) {
	if strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return "", "", false, ErrTarget
		}
		rest := s[end+1:]
		if rest != "" && (!strings.HasPrefix(rest, ":") || rest == ":") {
			return "", "", false, ErrTarget
		}
		return s[1:end], strings.TrimPrefix(rest, ":"), true, nil
	}
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, "", false, nil
	}
	if i == len(s)-1 {
		return "", "", false, ErrTarget
	}
	return s[:i], s[i+1:], false, nil
}

// portOf is a port 1..65535 in decimal without a sign or a leading zero.
func portOf(s string) (int, error) {
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 || s[0] == '+' || s[0] == '0' {
		return 0, ErrTarget
	}
	return p, nil
}

// dnsName is a host name of RFC 1123: labels of letters, digits and inner hyphens, 1-63 bytes
// each, at most 253 in all.
func dnsName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if !labelOK(l) {
			return false
		}
	}
	return true
}

const labelChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-"

func labelOK(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		if strings.IndexByte(labelChars, l[i]) < 0 {
			return false
		}
	}
	return true
}

// Address is host:port for dialing.
func (t Target) Address() string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

// Encrypted reports whether the transport protects the lines (status encrypted; F-04c 3.8.3).
func (t Target) Encrypted() bool { return t.Kind == KindTLS || t.Kind == KindCollector }

// Plain reports whether the transport is plain syslog (no confidentiality, RFC 5426, RFC 6587).
func (t Target) Plain() bool { return t.Kind == KindUDP || t.Kind == KindTCP }
