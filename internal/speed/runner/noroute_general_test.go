//go:build !router

package runner

import (
	"context"
	"net/netip"
	"testing"

	"nmb/internal/config/speedconf"
)

// LOGFIX 7c: a name whose only addresses are of a family without a route is no_route, stored,
// with no engine started; not dns_failed.
func TestNameWithoutRoutedAddress(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "iperf.example" })
	f.r.o.Resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, ErrNoRoute }
	if v := f.person(); v.Rows[0].ReasonCode != string(ReasonNoRoute) || !v.Rows[0].Stored || len(f.eng.calls()) != 0 {
		t.Errorf("%+v", v)
	}
}
