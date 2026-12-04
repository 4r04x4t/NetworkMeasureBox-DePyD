//go:build !router

package wifi

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestHarnessStation is run by tools/wifi-harness.sh only (root, a network namespace that holds
// one mac80211_hwsim radio; the access point is wpa_supplicant in AP mode on the other radio):
// the real wpa_supplicant, started and driven by the station over its control socket, joins
// the WPA2/WPA3 network, disconnects, and is stopped.
func TestHarnessStation(t *testing.T) {
	iface := os.Getenv("NMB_WIFI_HARNESS")
	if iface == "" {
		t.Skip("run by tools/wifi-harness.sh only")
	}
	dir := shortDir(t)
	st := New(Paths{Dir: dir, Root: t.TempDir(), Binary: os.Getenv("NMB_WIFI_BIN")}, nil, func(string) (int, error) { return 0, nil })
	defer st.Stop()
	ctx := context.Background()
	st.Apply(ctx, Plan{Manage: iface, Enabled: true, SSID: "nmb harness", Pass: Secret("harness pass 1"), Country: "HU"}, nil)
	_ = st.Scan(ctx)
	deadline := time.Now().Add(45 * time.Second)
	var s Status
	for time.Now().Before(deadline) {
		if s = st.Refresh(ctx); s.State == StateConnected {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if s.State != StateConnected || s.SSID != "nmb harness" {
		t.Fatalf("not connected: %+v", s)
	}
	t.Logf("connected: %+v", s)
	if err := st.Disconnect(ctx); err != nil {
		t.Fatal(err)
	}
	st.Apply(ctx, Plan{}, nil)
	if s := st.Status(); s.State != StateOff {
		t.Fatalf("not off: %+v", s)
	}
}
