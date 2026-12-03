//go:build !router

package fulld

import (
	"context"
	"errors"
	"net/netip"
	"runtime/debug"
	"testing"
)

// IPERF-RESOLVE: the general build's runner gets a resolver for iPerf3 server names.
func TestSpeedRunResolvesIperfNames(t *testing.T) {
	d := speedRun(func() (*debug.BuildInfo, bool) { return nil, false }, StateOpener{})
	if d.Engine == nil || d.Resolve == nil {
		t.Fatalf("engine %v, resolver set %v", d.Engine != nil, d.Resolve != nil)
	}
}

// IPv4 first, IPv6 when the name has no IPv4 address, an error when it has none.
func TestResolveIperf(t *testing.T) {
	table := map[string][]netip.Addr{
		"ip4/both.example": {netip.MustParseAddr("192.0.2.7")},
		"ip6/both.example": {netip.MustParseAddr("2001:db8::7")},
		"ip6/v6.example":   {netip.MustParseAddr("2001:db8::6")},
	}
	var asked []string
	look := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		asked = append(asked, network+"/"+host)
		if a, ok := table[network+"/"+host]; ok {
			return a, nil
		}
		return nil, errors.New("nxdomain")
	}
	res := resolveIperf(look)
	for host, want := range map[string]string{"both.example": "192.0.2.7", "v6.example": "2001:db8::6"} {
		a, err := res(context.Background(), host)
		if err != nil || len(a) == 0 || a[0].String() != want {
			t.Errorf("%s: %v %v, want %s", host, a, err, want)
		}
	}
	if a, err := res(context.Background(), "none.example"); err == nil || len(a) != 0 {
		t.Errorf("none.example: %v %v", a, err)
	}
	if asked[0] != "ip4/both.example" || len(asked) != 5 {
		t.Errorf("lookups %v", asked)
	}
}
