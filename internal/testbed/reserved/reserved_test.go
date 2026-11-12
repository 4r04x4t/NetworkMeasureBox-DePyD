package reserved_test

import (
	"net/netip"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

// documentation are the ranges of RFC 5737 and RFC 3849, written out here once more so that a
// change of the package's own constants is noticed.
func documentation() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"),
	}
}

func inDocumentation(a netip.Addr) bool {
	for _, p := range documentation() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// REQ-RM-1102, REQ-RM-1115, REQ-WP-0039: every address the package makes is in a documentation
// range, and IsReserved accepts exactly those and loopback.
func TestAllAddressesInDocumentationRanges(t *testing.T) {
	for _, b := range []reserved.Block{reserved.BlockBoxWAN, reserved.BlockISP, reserved.BlockInternet} {
		for n := 1; n <= 254; n++ {
			a := reserved.IPv4(b, n)
			if !inDocumentation(a) || !reserved.IsReserved(a) {
				t.Fatalf("block %d host %d: %s", b, n, a)
			}
		}
	}
	for _, nh := range [][2]int{{0, 1}, {1, 2}, {0xffff, 0xffff}} {
		a := reserved.IPv6(nh[0], nh[1])
		if !inDocumentation(a) || !reserved.IsReserved(a) {
			t.Fatalf("IPv6 %v: %s", nh, a)
		}
	}
	for _, s := range []string{"192.0.0.1", "198.18.0.1", "10.0.0.1", "3fff::1", "::ffff:192.168.1.1"} {
		if reserved.IsReserved(netip.MustParseAddr(s)) {
			t.Errorf("%s accepted as reserved", s)
		}
	}
	if !reserved.IsReserved(netip.MustParseAddr("::ffff:192.0.2.7")) || !reserved.IsReserved(netip.MustParseAddr("::1")) {
		t.Error("a mapped documentation address or loopback refused")
	}
}

func TestOutOfRangeHostPanics(t *testing.T) {
	for _, n := range []int{0, 255, -1} {
		if !panics(func() { reserved.IPv4(reserved.BlockISP, n) }) {
			t.Errorf("host %d made an address", n)
		}
	}
}

func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

// REQ-RM-1102: MAC addresses are locally administered unicast (02:00:00:...).
func TestMacsLocallyAdministered(t *testing.T) {
	for _, m := range []string{reserved.MAC(0, 0, 0), reserved.MAC(1, 2, 3), reserved.MAC(255, 255, 255)} {
		first := m[:2]
		if first != "02" || !reserved.IsReservedMAC(m) {
			t.Fatalf("%s is not locally administered unicast of the test bed's form", m)
		}
	}
	for _, m := range []string{"06:11:22:33:44:55", "02:00:01:00:00:00", "02:00:00:0g:00:00", "02:00:00:00:00"} {
		if reserved.IsReservedMAC(m) {
			t.Errorf("%s accepted", m)
		}
	}
}

func TestNamesReserved(t *testing.T) {
	if h := reserved.Host("isp"); h != "isp.example.test" || !reserved.IsReservedName(h) || !reserved.NoPublicAddress(h) {
		t.Fatalf("Host: %s", h)
	}
	// RFC 2606 section 3 names are reserved but IANA serves them: data, never a place to connect.
	for _, n := range []string{"example.com", "www.example.org", "isp.example.net"} {
		if !reserved.IsReservedName(n) || reserved.NoPublicAddress(n) {
			t.Errorf("%s: reserved %v, no public address %v", n, reserved.IsReservedName(n), reserved.NoPublicAddress(n))
		}
	}
	for _, n := range []string{"localhost", "a.localhost", "x.invalid", "host.example", "box.test."} {
		if !reserved.NoPublicAddress(n) {
			t.Errorf("%s can resolve publicly?", n)
		}
	}
	for _, n := range []string{"example.net", "a.b.example.org.", "box.test", "test"} {
		if !reserved.IsReservedName(n) {
			t.Errorf("%s refused", n)
		}
	}
	for _, n := range []string{"example.com.evil", "notexample.com", "testing", "example.co"} {
		if reserved.IsReservedName(n) {
			t.Errorf("%s accepted", n)
		}
	}
}

func TestTokensAndBootIDs(t *testing.T) {
	if tok := reserved.Token(7); tok != "test-token-0000000000000007" {
		t.Fatalf("Token(7) = %s", tok)
	}
	id := reserved.BootID(1)
	if id != "00000001-0000-4000-8000-000000000000" || !strings.HasPrefix(reserved.BootID(0x2a), "0000002a-") {
		t.Fatalf("BootID: %s", id)
	}
}
