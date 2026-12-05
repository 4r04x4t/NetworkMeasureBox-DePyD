//go:build !router

package fulld

import (
	"context"
	"errors"
	"net/netip"
	"runtime/debug"
	"testing"

	"nmb/internal/speed/runner"
)

// LOGFIX 7c: the runner's iPerf3 server names are resolved (before: Resolve was never set, so
// every named server was dns_failed), IPv4 first, a family without a default route is not
// asked first, and a name only in an unrouted family is ErrNoRoute.
func TestRoutedResolve(t *testing.T) {
	v4, v6 := netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("2001:db8::7")
	zone := map[string]map[string][]netip.Addr{
		"both":   {"ip4": {v4}, "ip6": {v6}},
		"v6only": {"ip6": {v6}},
	}
	look := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if a := zone[host][network]; len(a) > 0 {
			return a, nil
		}
		return nil, errors.New("no such host")
	}
	v4only := func(f int) (string, error) {
		if f == 4 {
			return "eth0", nil
		}
		return "", errors.New("no route")
	}
	r := routedResolve(look, v4only)
	if a, err := r(context.Background(), "both"); err != nil || a[0] != v4 {
		t.Fatalf("both: %v %v", a, err)
	}
	if _, err := r(context.Background(), "v6only"); !errors.Is(err, runner.ErrNoRoute) {
		t.Fatalf("v6only without IPv6: %v", err)
	}
	if _, err := r(context.Background(), "none"); err == nil || errors.Is(err, runner.ErrNoRoute) {
		t.Fatalf("none: %v", err)
	}
	dual := routedResolve(look, func(int) (string, error) { return "eth0", nil })
	if a, err := dual(context.Background(), "v6only"); err != nil || a[0] != v6 {
		t.Fatalf("v6only with IPv6: %v %v", a, err)
	}
	if speedRun(func() (*debug.BuildInfo, bool) { return nil, false }, StateOpener{}, nil).Resolve == nil {
		t.Fatal("the runner has no resolver")
	}
}
