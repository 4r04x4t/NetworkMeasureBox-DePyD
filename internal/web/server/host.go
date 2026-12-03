//go:build !router

package server

import (
	"net/netip"
	"strings"
)

// The Host check (F-04e 4.5): a page of another site that points its own name at this box
// (DNS rebinding) sends that name as Host and is refused with 421. Allowed are "localhost", a
// loopback address, the address the connection arrived on (by definition one of the box's
// own), and what Config.Names lists (the host name, <hostname>.local, the addresses of the
// interfaces, [web] host_names); each with or without a port.

const (
	maxHostBytes = 253 + len("[]:65535")
	maxPortChars = 5
)

// hostAllowed checks a Host header (or HTTP/2 :authority) value.
func hostAllowed(header string, local netip.Addr, names []string) bool {
	if header == "" || len(header) > maxHostBytes {
		return false
	}
	host, bracketed, ok := splitHost(header)
	if !ok {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		name := strings.TrimSuffix(strings.ToLower(host), ".")
		return !bracketed && (name == "localhost" || namesHaveName(names, name))
	}
	if addr.Zone() != "" || bracketed != addr.Is6() {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || (local.IsValid() && addr == local.Unmap().WithZone("")) || namesHaveAddr(names, addr.String())
}

// splitHost takes the port off: "[v6]" or "[v6]:port" (bracketed), "host" or "host:port".
func splitHost(header string) (host string, bracketed, ok bool) {
	rest, hasPort := "", false
	if strings.HasPrefix(header, "[") {
		end := strings.IndexByte(header, ']')
		if end < 0 {
			return "", true, false
		}
		host, rest, bracketed = header[1:end], header[end+1:], true
		if hasPort = rest != ""; hasPort && rest[0] != ':' {
			return "", true, false
		}
		rest = strings.TrimPrefix(rest, ":")
	} else {
		host, rest, hasPort = strings.Cut(header, ":")
	}
	return host, bracketed, host != "" && (!hasPort || portText(rest))
}

func portText(p string) bool {
	if p == "" || len(p) > maxPortChars {
		return false
	}
	for _, c := range []byte(p) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// namesHaveAddr reports whether an address (canonical text) is among the listed names.
func namesHaveAddr(names []string, want string) bool {
	for _, n := range names {
		if a, err := netip.ParseAddr(n); err == nil && a.Unmap().String() == want {
			return true
		}
	}
	return false
}

// namesHaveName reports whether a lower-case host name is among the listed names. A listed
// address is never matched as a name (found by FuzzHost: "192.0.2.9." is no address literal
// and must not pass because 192.0.2.9 is listed).
func namesHaveName(names []string, want string) bool {
	for _, n := range names {
		if _, err := netip.ParseAddr(n); err == nil {
			continue
		}
		if strings.TrimSuffix(strings.ToLower(n), ".") == want {
			return true
		}
	}
	return false
}
