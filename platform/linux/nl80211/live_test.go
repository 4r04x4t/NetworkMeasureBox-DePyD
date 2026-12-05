//go:build !router

package nl80211

import (
	"context"
	"testing"

	"nmb/internal/testbed/tier"
)

// TestLiveRead reads the radios and the kernel's scan list of this machine, read only (no scan
// is started, nothing is changed); run by hand with NMB_NL80211_LIVE=1 on a box with Wi-Fi.
func TestLiveRead(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_NL80211_LIVE") // by hand: NMB_TESTBED_TIERS=harness NMB_NL80211_LIVE=1
	ctx := context.Background()
	b, err := Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	radios, err := b.Wiphys(ctx)
	if err != nil || len(radios) == 0 {
		t.Fatalf("radios %+v %v", radios, err)
	}
	t.Logf("radios: %+v", radios)
	ifs, err := b.Interfaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ifs {
		scan, err := b.Scan(ctx, x.Index)
		t.Logf("%s wiphy %d: %d networks (%v)", x.Name, x.Wiphy, len(scan), err)
		for _, s := range scan {
			if s.Security == "" || (s.FreqMHz > 0 && s.Channel == 0) {
				t.Errorf("undecoded: freq %d channel %d security %q", s.FreqMHz, s.Channel, s.Security)
			}
			t.Logf("  ch %d %s %d dBm", s.Channel, s.Security, s.SignalDBm) // no name: the networks around are personal
		}
	}
}
