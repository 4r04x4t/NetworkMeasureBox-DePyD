package netx

import (
	"errors"
	"strings"
	"testing"
)

// SPD1-R8: the ifname grammar of F-04a 3.3.
func TestValidLink(t *testing.T) {
	for _, ok := range []string{"lo", "eth0", "br-lan", "wlan0.sta1", "pppoe-wan", "a", "A_b", strings.Repeat("x", 15), "0"} {
		if !ValidLink(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "-eth0", ".x", "_x", "eth 0", "eth/0", "eth0\n", strings.Repeat("x", 16), "ä", "eth:0", ".."} {
		if ValidLink(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := Pinned("bad/name"); !errors.Is(err, ErrBadLink) {
		t.Fatalf("Pinned: %v", err)
	}
	if _, err := (Dialer{Link: "x y"}).DialContext(t.Context(), "tcp", loopback9); !errors.Is(err, ErrBadLink) {
		t.Fatalf("literal dialer with a bad link: %v", err)
	}
}

// loopback9 is the loopback discard port (never dialled: the link is refused first).
const loopback9 = "127.0.0.1:9"
