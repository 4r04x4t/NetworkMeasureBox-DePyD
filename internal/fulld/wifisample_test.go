//go:build !router

package fulld

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"nmb/internal/netdsvc"
	"nmb/internal/store/sqlite"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/platform/linux/nl80211"
)

func TestWifiRows(t *testing.T) {
	ts := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	st := netdsvc.WifiStatus{State: netdsvc.WifiOK, Ifaces: []netdsvc.WifiIface{
		{Iface: nl80211.Iface{Index: 3, Name: "wlan0", Type: "station", FreqMHz: 5240},
			Link: nl80211.Link{Connected: true, SignalDBm: -28, SignalAvgDBm: -30, TxKbps: 390000, RxKbps: 6000}},
		{Iface: nl80211.Iface{Index: 4, Name: "wlan1", Type: "station"}},                                               // not connected
		{Iface: nl80211.Iface{Index: 5, Name: "ap0", Type: "ap"}, Link: nl80211.Link{Connected: true, SignalDBm: -40}}, // not a station
		{Iface: nl80211.Iface{Index: 6, Name: "wlan2", Type: "station"}, Link: nl80211.Link{Connected: true, SignalDBm: -70}},
	}}
	rows := wifiRows(ts, st)
	if len(rows) != 2 || rows[0].Iface != "wlan0" || rows[0].SignalDBm != -28 || rows[1].Iface != "wlan2" {
		t.Fatalf("rows %+v", rows)
	}
	if v, _ := rows[0].TxKbps.Get(); v != 390000 {
		t.Errorf("tx %d", v)
	}
	if _, ok := rows[1].TxKbps.Get(); ok {
		t.Error("an unknown rate is stored as 0")
	}
	if v, _ := rows[0].FreqMHz.Get(); v != 5240 {
		t.Errorf("freq %d", v)
	}
}

// The sampler stores a row at the minute's start; a failed read before it stored nothing.
func TestWifiSamplerRun(t *testing.T) {
	clk := fakeclock.New(time.Date(2026, 12, 3, 10, 0, 30, 0, time.UTC), nil)
	var mu sync.Mutex
	var got []sqlite.WifiSample
	fail := true
	reads := make(chan struct{}, 2)
	w := wifiSampler{clk: clk,
		read: func(context.Context) (netdsvc.WifiStatus, error) {
			mu.Lock()
			defer mu.Unlock()
			reads <- struct{}{}
			if fail {
				fail = false
				return netdsvc.WifiStatus{}, errors.New("unreachable")
			}
			return netdsvc.WifiStatus{State: netdsvc.WifiOK, Ifaces: []netdsvc.WifiIface{{Iface: nl80211.Iface{Name: "wlan0", Type: "station"},
				Link: nl80211.Link{Connected: true, SignalDBm: -50}}}}, nil
		},
		add: func(_ context.Context, rows []sqlite.WifiSample) error {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, rows...)
			return nil
		}}
	stop := make(chan struct{})
	done := make(chan struct{})
	go w.run(stop, func() { close(done) })
	// Sync points: the ticker exists before time moves, and each tick's read happened before the
	// next one; the failed first read stores nothing, the second stores the row.
	if err := clk.BlockUntilPending(1, 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		clk.Advance(wifiEvery)
		if clk.Bound(reads, 0) {
			t.Fatal("no read after a tick")
		}
	}
	close(stop)
	<-done
	mu.Lock()
	defer mu.Unlock()
	if fail || len(got) == 0 || got[0].TS.Second() != 0 || got[0].SignalDBm != -50 {
		t.Fatalf("got %+v", got)
	}
}
