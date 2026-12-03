//go:build !router

package wg

import (
	"net/netip"
	"testing"
)

// The endpoint offered: the setting first, else the box address the request came to; never a
// loopback, tunnel or Tailscale address (brief N-13 4.7).
func TestSuggestion(t *testing.T) {
	// The tunnel and Tailscale ranges are not documentation blocks: built from bytes.
	tun4, tun6 := netip.AddrFrom4([4]byte{10, 8, 0, 1}), netip.AddrFrom16([16]byte{0xfd, 0x42, 0, 0x42, 0, 0x42, 15: 1})
	v := View{Subnet4: netip.PrefixFrom(tun4, 24).String(), Subnet6: netip.PrefixFrom(tun6, 64).String()}
	cases := map[netip.Addr]string{netip.MustParseAddr("192.0.2.10"): "192.0.2.10", netip.MustParseAddr("2001:db8::1"): "[2001:db8::1]",
		netip.MustParseAddr("127.0.0.1"): "", tun4: "", tun6: "", netip.AddrFrom4([4]byte{100, 100, 1, 1}): "",
		netip.AddrFrom16([16]byte{0xfe, 0x80, 15: 1}): "", netip.IPv6Unspecified(): ""}
	for in, want := range cases {
		if got := suggestion(in, v); got != want {
			t.Fatalf("%s: %q", in, got)
		}
	}
	if got := suggestion(netip.Addr{}, View{Endpoint: "box.example:4500"}); got != "box.example:4500" {
		t.Fatal(got)
	}
	bad := View{State: "x y", Register: "ok"}
	if bad.clean() {
		t.Fatal("text as a code")
	}
}
