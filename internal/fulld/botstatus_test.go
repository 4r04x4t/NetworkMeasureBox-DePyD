//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"nmb/internal/botstat"
	"nmb/internal/clock"
	"nmb/internal/dyndns"
	"nmb/internal/maint"
	"nmb/internal/netd/wifi"
	"nmb/internal/netdrivers"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
)

// BOTP slice 2: the bot's summaries hold counts and code words only; a service's name, a
// network's name, a key or a domain never reaches them.
func TestBotStatusSummaries(t *testing.T) {
	ctx := context.Background()
	raw := func(s string) func(context.Context) (json.RawMessage, error) {
		return func(context.Context) (json.RawMessage, error) { return json.RawMessage(s), nil }
	}
	r := botStatusReads{clk: clock.New(nil, nil),
		wifi: func(context.Context) (netdsvc.WifiStatus, error) {
			return netdsvc.WifiStatus{State: "ok", Ifaces: make([]netdsvc.WifiIface, 2), Station: &wifi.Status{State: "connected", SSID: "HomeNet-Secret", FreqMHz: 2412}}, nil
		},
		wg:      raw(`{"enabled":true,"port":51820,"public_endpoint":"vpn.example.org","peers":[{"name":"phone","public_key":"k"}]}`),
		ovpn:    raw(`{"state":"Running Now","settings":{"port":1194},"clients":[{},{}]}`),
		adblock: raw(`{"state":"on","lists":[{"id":"a","enabled":true},{"id":"b"}],"allow":["x.example"]}`),
		dyndns: func() (dyndns.Settings, *dyndns.Status) {
			return dyndns.Settings{Enabled: true, Provider: "duckdns", Domain: "mybox"}, &dyndns.Status{Result: "ok", LastTS: 100, IP: "198.51.100.1"}
		},
		maint: func() (maint.Status, error) {
			return maint.Status{Drivers: maint.Drivers{MissingFirmware: []string{"a.bin"}, Unbound: make([]maint.Device, 3)}}, nil
		},
		ifaces: func() []netdrivers.Iface {
			return []netdrivers.Iface{{Name: "eth0", Bus: "pci", Vendor: "10ec", Device: "8168", Driver: "r8169"}, {Name: "wlan0"}}
		},
	}
	w, v, a, d, dr := r.wifiSummary(ctx), r.vpnSummary(ctx), r.adblockSummary(ctx), r.dyndnsSummary(), r.driversSummary()
	if w != (botstat.Wifi{State: "ok", Radios: 2, Station: "connected", FreqMHz: 2412}) || !w.Check() {
		t.Errorf("wifi %+v", w)
	}
	if v.WireGuard != (botstat.Server{State: "on", Port: 51820, Peers: 1}) || v.OpenVPN != (botstat.Server{State: "unknown", Port: 1194, Peers: 2}) || !v.Check() {
		t.Errorf("vpn %+v", v)
	}
	if a != (botstat.Adblock{State: "on", Lists: 1}) || d != (botstat.Dyndns{Enabled: true, Provider: "duckdns", Result: "ok", LastTS: 100}) {
		t.Errorf("adblock %+v dyndns %+v", a, d)
	}
	if !driversOK(dr) {
		t.Errorf("drivers %+v", dr)
	}
	all, _ := json.Marshal([]any{w, v, a, d, dr})
	for _, secret := range []string{"HomeNet", "vpn.example", "phone", "mybox", "198.51", "a.bin", "x.example"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("%q in %s", secret, all)
		}
	}
}

// TestBotStatusUnavailable: a silent service is "unavailable"; every verb is for root only.
func TestBotStatusUnavailable(t *testing.T) {
	ctx := context.Background()
	fail := func(context.Context) (json.RawMessage, error) { return nil, errors.New("down") }
	r := botStatusReads{clk: clock.New(nil, nil), wifi: func(context.Context) (netdsvc.WifiStatus, error) { return netdsvc.WifiStatus{}, errors.New("down") },
		wg: fail, ovpn: fail, adblock: fail, dyndns: func() (dyndns.Settings, *dyndns.Status) { return dyndns.Settings{}, nil },
		maint: func() (maint.Status, error) { return maint.Status{}, errors.New("none") }}
	if r.wifiSummary(ctx).State != botstat.Unavailable || r.vpnSummary(ctx).OpenVPN.State != botstat.Unavailable ||
		r.adblockSummary(ctx).State != botstat.Unavailable || r.driversSummary().Known || r.dyndnsSummary().Enabled {
		t.Error("a silent service not unavailable")
	}
	var names []string
	for _, vb := range r.verbs() {
		names = append(names, vb.Name)
		if !slices.Equal(vb.Callers.Components, []string{routerd.RootComponent}) || vb.Callers.AnyComponent {
			t.Errorf("%s callers %+v", vb.Name, vb.Callers)
		}
	}
	if !slices.Equal(names, botstat.Verbs()) {
		t.Errorf("verbs %v", names)
	}
}

func driversOK(dr botstat.Drivers) bool {
	return dr.Known && dr.MissingFirmware == 1 && dr.Unbound == 3 && len(dr.Ifaces) == 2 && dr.Check() &&
		dr.Ifaces[0] == (botstat.DriverIface{Name: "eth0", Bus: "pci", IDs: "10ec:8168", Driver: "r8169"}) && dr.Ifaces[1].IDs == ""
}

func TestBotHealthSummary(t *testing.T) {
	want := botstat.Health{CPUTempKnown: true, CPUTempC: 61.5, DiskKnown: true, DiskTotalMB: 16000, DiskFreeMB: 3200, DiskFreePct: 20, MinFreeMB: 512}
	r := botStatusReads{health: func() botstat.Health { return want }}
	if got := r.healthSummary(); got != want || !got.Check() {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	bad := botStatusReads{health: func() botstat.Health { return botstat.Health{CPUTempKnown: true, CPUTempC: 999} }}
	if got := bad.healthSummary(); got != (botstat.Health{}) {
		t.Fatalf("bad health not zeroed: %+v", got)
	}
}
