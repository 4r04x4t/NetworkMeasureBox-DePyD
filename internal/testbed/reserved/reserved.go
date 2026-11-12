// Package reserved is the only source of addresses, names, MAC addresses, tokens and boot ids in
// the test bed and in the tests that use it (brief F-06 5.4.6; REQ-RM-1102, REQ-RM-1115,
// REQ-WP-0039). Every value lies in a range that no real network, person or box uses: the
// documentation ranges of RFC 5737 and RFC 3849, the names of RFC 2606 and RFC 6761, locally
// administered MAC addresses, and tokens that say they are made up.
//
// The package does no I/O and may be called from package initialisation (brief F-06 5.8).
package reserved

import (
	"fmt"
	"net/netip"
	"strings"
)

// BoxWAN is the box's WAN side (TEST-NET-1, RFC 5737).
func BoxWAN() netip.Prefix { return netip.MustParsePrefix("192.0.2.0/24") }

// ISP is the provider's side of the WAN cable (TEST-NET-2).
func ISP() netip.Prefix { return netip.MustParsePrefix("198.51.100.0/24") }

// Internet holds the "internet" servers behind the provider (TEST-NET-3).
func Internet() netip.Prefix { return netip.MustParsePrefix("203.0.113.0/24") }

// IPv6Doc is the IPv6 documentation prefix (RFC 3849).
func IPv6Doc() netip.Prefix { return netip.MustParsePrefix("2001:db8::/32") }

// v4Blocks are the IPv4 blocks a test may use, in the order of their Block constants.
func v4Blocks() []netip.Prefix { return []netip.Prefix{BoxWAN(), ISP(), Internet()} }

// Block names one IPv4 documentation block.
type Block int

// The IPv4 blocks by role.
const (
	BlockBoxWAN Block = iota
	BlockISP
	BlockInternet
)

// maxHost is the highest host number inside a /24 that is neither the network nor the broadcast.
const maxHost = 254

// IPv4 returns host n (1-254) of the block. Any other n is a programming error of the test and
// panics, so no address outside the block can be made.
func IPv4(b Block, n int) netip.Addr {
	if b < BlockBoxWAN || b > BlockInternet {
		panic(fmt.Sprintf("reserved: unknown block %d", b))
	}
	if n < 1 || n > maxHost {
		panic(fmt.Sprintf("reserved: host %d outside 1-%d", n, maxHost))
	}
	a := v4Blocks()[b].Addr().As4()
	return netip.MustParseAddr(fmt.Sprintf("%d.%d.%d.%d", a[0], a[1], a[2], n))
}

// IPv6 returns 2001:db8:<net>::<host> for net 0-65535 and host 1-65535.
func IPv6(net, host int) netip.Addr {
	if net < 0 || net > 0xffff || host < 1 || host > 0xffff {
		panic(fmt.Sprintf("reserved: IPv6 net %d host %d out of range", net, host))
	}
	return netip.MustParseAddr(fmt.Sprintf("2001:db8:%x::%x", net, host))
}

// IsReserved reports whether a is in one of the documentation ranges or is loopback.
func IsReserved(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() {
		return true
	}
	for _, p := range v4Blocks() {
		if p.Contains(a) {
			return true
		}
	}
	return IPv6Doc().Contains(a)
}

// MAC returns 02:00:00:<node>:<cable>:<end>: a locally administered unicast address (bit 1 of
// the first octet set, bit 0 clear) that names the node, the cable and the cable end.
func MAC(node, cable, end int) string {
	for _, v := range []int{node, cable, end} {
		if v < 0 || v > 0xff {
			panic(fmt.Sprintf("reserved: MAC part %d outside 0-255", v))
		}
	}
	return fmt.Sprintf("02:00:00:%02x:%02x:%02x", node, cable, end)
}

// macPrefix is the prefix every test MAC address carries.
const macPrefix = "02:00:00:"

// IsReservedMAC reports whether s is a MAC address of the test bed's form.
func IsReservedMAC(s string) bool {
	if len(s) != len("02:00:00:00:00:00") || !strings.HasPrefix(strings.ToLower(s), macPrefix) {
		return false
	}
	for i := len(macPrefix); i < len(s); i++ {
		c := s[i]
		sep := (i-len(macPrefix))%3 == 2
		if sep != (c == ':') {
			return false
		}
		if !sep && !isHex(c) {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// reservedDomains are the second-level names of RFC 2606 section 3. They are reserved for
// documentation, but IANA serves them: they resolve to public addresses.
func reservedDomains() []string { return []string{"example.com", "example.net", "example.org"} }

// specialTLDs are the top-level names of RFC 2606 section 2 and RFC 6761 section 6, which are not
// delegated in the root zone: a name below one of them never resolves to a public address
// (localhost and its subdomains resolve to loopback).
func specialTLDs() []string { return []string{"test", "example", "invalid", "localhost"} }

// hostDomain is the domain of Host: below .test (RFC 6761 section 6.2), so a lookup of it can
// never lead to a public server.
const hostDomain = "example.test"

// Host returns <label>.example.test. The label must be a plain DNS label.
func Host(label string) string {
	if !validLabel(label) {
		panic(fmt.Sprintf("reserved: %q is not a DNS label", label))
	}
	return label + "." + hostDomain
}

// IsReservedName reports whether name is one of the reserved names (the documentation domains
// of RFC 2606 or a special top-level name of RFC 2606 and RFC 6761) or below one of them.
func IsReservedName(name string) bool {
	return NoPublicAddress(name) || below(name, reservedDomains())
}

// NoPublicAddress reports whether name can never resolve to a public address: localhost, or a
// name below .test, .example, .invalid or .localhost. Names below example.com, .net and .org are
// reserved but resolve publicly, so they are false: a test may write them as data, never connect
// to them (REQ-CL-0234: no internet).
func NoPublicAddress(name string) bool {
	return below(name, specialTLDs())
}

// below reports whether name equals one of the domains or lies below one of them.
func below(name string, domains []string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	for _, d := range domains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

func validLabel(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
		if !ok {
			return false
		}
	}
	return true
}

// TokenPrefix starts every made-up secret, so a leaked one is recognisable as fake.
const TokenPrefix = "test-token-"

// Token returns the made-up secret number n (n >= 0): "test-token-" and 16 decimal digits. Such
// a value cannot be a real key of any service the box talks to.
func Token(n int) string {
	if n < 0 {
		panic("reserved: negative token number")
	}
	return fmt.Sprintf("%s%016d", TokenPrefix, n)
}

// BootID returns the made-up boot id number n (1 to 0xffffffff) in the form of
// /proc/sys/kernel/random/boot_id: 0000000n-0000-4000-8000-000000000000 (n in 8 hex digits).
// Its first 8 hex digits, the part F-04c 3.1 shows, are n.
func BootID(n uint32) string {
	if n == 0 {
		panic("reserved: boot id 0 is not used (0 looks like 'unset')")
	}
	return fmt.Sprintf("%08x-0000-4000-8000-000000000000", n)
}
