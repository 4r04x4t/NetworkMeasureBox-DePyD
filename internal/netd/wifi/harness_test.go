//go:build !router

package wifi

import (
	"context"
	"nmb/internal/clock"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

// TestHarnessStation is run by tools/wifi-harness.sh only (root, a network namespace that holds
// one mac80211_hwsim radio; the access point is wpa_supplicant in AP mode on the other radio):
// the real wpa_supplicant, started and driven by the station over its control socket, joins
// the WPA2/WPA3 network, disconnects, and is stopped.
func TestHarnessStation(t *testing.T) {
	tier.Need(t, tier.Harness)
	iface := tier.Require(t, "NMB_WIFI_HARNESS") // tools/wifi-harness.sh
	dir := shortDir(t)
	st := New(Paths{Dir: dir, Root: t.TempDir(), Binary: tier.Require(t, "NMB_WIFI_BIN")}, clock.New(nil, nil), nil, func(string) (int, error) { return 0, nil })
	defer st.Stop()
	ctx := context.Background()
	st.Apply(ctx, Plan{Manage: iface, Enabled: true, SSID: "nmb harness", Pass: Secret("harness pass 1"), Country: "HU"}, nil)
	_ = st.Scan(ctx)
	s := waitConnected(ctx, st)
	if s.State != StateConnected || s.SSID != "nmb harness" {
		t.Fatalf("not connected: %+v", s)
	}
	t.Logf("connected: %+v", s)
	if err := st.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	// WIFI-CLIENT: the same network joined as a picked one (Join), not from the plan.
	if err := st.Join(ctx, Network{SSID: "nmb harness", Pass: "harness pass 1"}); err != nil {
		t.Fatal(err)
	}
	if s = waitConnected(ctx, st); s.State != StateConnected {
		t.Fatalf("join: not connected: %+v", s)
	}
	t.Logf("joined: %+v", s)
	st.Apply(ctx, Plan{}, nil)
	if s := st.Status(); s.State != StateOff {
		t.Fatalf("not off: %+v", s)
	}
}

// TestHarnessAP is the other way round: the station serves the access point (mode=2), and a
// plain wpa_supplicant client in the other namespace joins it with WPA3 or WPA2.
func TestHarnessAP(t *testing.T) {
	tier.Need(t, tier.Harness)
	iface := tier.Require(t, "NMB_WIFI_HARNESS_AP") // tools/wifi-harness.sh
	st := New(Paths{Dir: shortDir(t), Root: t.TempDir(), Binary: tier.Require(t, "NMB_WIFI_BIN")}, clock.New(nil, nil), nil, func(string) (int, error) { return 0, nil })
	defer st.Stop()
	ctx := context.Background()
	st.Apply(ctx, Plan{Manage: iface, Country: "HU", AP: &AP{SSID: "nmb ap", PSK: "harness pass 1", Security: "mixed", FreqMHz: 2437}}, nil)
	deadline := time.Now().Add(45 * time.Second)
	joined := ""
	for time.Now().Before(deadline) && joined == "" {
		if s := st.Refresh(ctx); s.State == StateAP {
			st.mu.Lock()
			a, err := st.ctrl.Request(ctx, "STA-FIRST")
			st.mu.Unlock()
			if err == nil && strings.Contains(a, "flags=") && strings.Contains(a, "[AUTHORIZED]") {
				joined = strings.SplitN(a, "\n", 2)[0]
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if joined == "" {
		t.Fatalf("no client joined: %+v", st.Refresh(ctx))
	}
	t.Logf("access point up, a client joined: %+v", st.Refresh(ctx))
	st.Apply(ctx, Plan{}, nil)
	if s := st.Status(); s.State != StateOff {
		t.Fatalf("not off: %+v", s)
	}
}

// waitConnected refreshes the station until it is connected or 45 s passed.
func waitConnected(ctx context.Context, st *Station) Status {
	deadline := time.Now().Add(45 * time.Second)
	var s Status
	for time.Now().Before(deadline) {
		if s = st.Refresh(ctx); s.State == StateConnected {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return s
}
