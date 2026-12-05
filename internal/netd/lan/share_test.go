package lan

import (
	"net/netip"
	"testing"
	"time"
)

// The share's range is Python's: hosts 100..200 of a /24, the last hosts of a small subnet;
// the box inside the range keeps the range (the pool skips it, as Python's dnsmasq did); the
// subnet's own or broadcast address, a host prefix or IPv6 are refused.
func TestSharePlan(t *testing.T) {
	cases := []struct{ addr, start, end string }{
		{"192.168.77.1/24", "192.168.77.100", "192.168.77.200"},
		{"10.20.0.1/16", "10.20.0.100", "10.20.0.200"},
		{"192.168.9.1/29", "192.168.9.5", "192.168.9.6"},
		{"192.168.77.150/24", "192.168.77.100", "192.168.77.200"},
		{"192.168.77.100/24", "192.168.77.100", "192.168.77.200"},
		{"192.168.9.6/29", "192.168.9.5", "192.168.9.6"},
	}
	for _, c := range cases {
		p, err := SharePlan(netip.MustParsePrefix(c.addr), time.Hour)
		if err != nil || p.Start.String() != c.start || p.End.String() != c.end || !p.DHCP || p.Addr.String() != c.addr || p.Lease != time.Hour {
			t.Errorf("%s: %+v %v", c.addr, p, err)
		}
	}
	for _, bad := range []string{"192.168.77.255/24", "192.168.77.0/24", "192.168.77.1/30", "192.168.77.1/32", "10.0.0.1/7", "fd00::1/64"} {
		if _, err := SharePlan(netip.MustParsePrefix(bad), time.Hour); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := SharePlan(netip.Prefix{}, time.Hour); err == nil {
		t.Error("no address accepted")
	}
}
