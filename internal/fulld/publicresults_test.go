//go:build !router

package fulld

import (
	"net/netip"
	"testing"

	"nmb/internal/config/schema"
)

// TestLanPeer (SMALLGAPS d): only an RFC 1918, ULA or link-local client on the link of a LAN
// interface; never loopback, CGNAT, a public address, a VPN, tunnel or PPP link, or an address
// routed in from elsewhere.
func TestLanPeer(t *testing.T) {
	ifaces := map[string]string{"192.168.8.1:80": "br-lan", "10.9.0.1:80": "wg0", "100.70.0.1:80": "tailscale0",
		"10.64.0.1:80": "ppp0", "172.16.0.1:80": "nmbwg0", "[fd00::1]:80": "br-lan"}
	pfx := map[string][]netip.Prefix{"br-lan": {netip.MustParsePrefix("192.168.8.1/24"), netip.MustParsePrefix("fd00::1/64")},
		"wg0": {netip.MustParsePrefix("10.9.0.1/24")}, "tailscale0": {netip.MustParsePrefix("100.70.0.1/32")},
		"ppp0": {netip.MustParsePrefix("10.64.0.1/32")}, "nmbwg0": {netip.MustParsePrefix("172.16.0.1/24")}}
	peer := lanPeer(func(l netip.AddrPort) (string, bool) { n, ok := ifaces[l.String()]; return n, ok },
		func(n string) []netip.Prefix { return pfx[n] })
	for _, c := range []struct {
		peer, local string
		want        bool
	}{
		{"192.168.8.20", "192.168.8.1:80", true},
		{"::ffff:192.168.8.20", "192.168.8.1:80", true},
		{"fd00::20", "[fd00::1]:80", true},
		{"192.168.9.20", "192.168.8.1:80", false}, // routed in, not on the link
		{"127.0.0.1", "192.168.8.1:80", false},
		{"100.70.0.2", "100.70.0.1:80", false},
		{"10.9.0.2", "10.9.0.1:80", false},
		{"10.64.0.2", "10.64.0.1:80", false},
		{"172.16.0.2", "172.16.0.1:80", false}, // NMB's own WireGuard link
		{"203.0.113.9", "192.168.8.1:80", false},
		{"192.168.8.20", "192.0.2.1:80", false}, // unknown interface
	} {
		if got := peer(netip.MustParseAddr(c.peer), netip.MustParseAddrPort(c.local)); got != c.want {
			t.Errorf("%s on %s: %v", c.peer, c.local, got)
		}
	}
}

// TestPublicResultsSwitch: off unless root's file sets a true word; the page's file cannot open it.
func TestPublicResultsSwitch(t *testing.T) {
	p := boxPlaces(t)
	on := p.publicResults(schema.Load())
	if on() {
		t.Fatal("on by default")
	}
	writeRootConf(t, p, "public_results = yes\n")
	if !on() {
		t.Fatal("root's true word not taken")
	}
	writeRootConf(t, p, "public_results = maybe\n")
	if on() {
		t.Fatal("an invalid word opened it")
	}
}
