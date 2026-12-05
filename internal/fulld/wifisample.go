//go:build !router

package fulld

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/wifi"
	"nmb/internal/web/server"
	"nmb/platform/linux/nl80211"
)

// The Wi-Fi link beside the probe (brief N-07a): once a minute the daemon asks nmb-netd for the
// Wi-Fi state ("wifi", read-only) and stores each connected station's signal and bit rates in
// wifi_sample. nmbd opens no nl80211 socket itself; without netd or without Wi-Fi nothing is
// stored. No network name and no hardware address are stored.

// wifiEvery is the sampling period: one row a minute, like the probe's minute rows.
const wifiEvery = time.Minute

// wifiRows turns netd's answer into the minute's rows.
func wifiRows(ts time.Time, st netdsvc.WifiStatus) []sqlite.WifiSample {
	var out []sqlite.WifiSample
	for _, x := range st.Ifaces {
		l := x.Link
		if x.Type != "station" || !l.Connected || l.SignalDBm == 0 {
			continue
		}
		r := sqlite.WifiSample{TS: ts, Iface: x.Name, SignalDBm: int64(l.SignalDBm)}
		if l.SignalAvgDBm != 0 {
			r.SignalAvgDBm = store.Some(int64(l.SignalAvgDBm))
		}
		if l.TxKbps > 0 {
			r.TxKbps = store.Some(int64(l.TxKbps))
		}
		if l.RxKbps > 0 {
			r.RxKbps = store.Some(int64(l.RxKbps))
		}
		if x.FreqMHz > 0 {
			r.FreqMHz = store.Some(int64(x.FreqMHz))
		}
		out = append(out, r)
	}
	return out
}

// wifiSampler runs until stop: read, store, wait. A failed read or write is skipped (the next
// minute tries again); it never blocks the probe.
type wifiSampler struct {
	clk  clock.Clock
	read func(ctx context.Context) (netdsvc.WifiStatus, error)
	add  func(ctx context.Context, rows []sqlite.WifiSample) error
}

func (w wifiSampler) once() {
	ctx, cancel := w.clk.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := w.read(ctx)
	if err != nil {
		return
	}
	ts := w.clk.Wall().UTC().Truncate(wifiEvery)
	if rows := wifiRows(ts, st); len(rows) > 0 {
		_ = w.add(ctx, rows)
	}
}

func (w wifiSampler) run(stop <-chan struct{}, done func()) {
	defer done()
	t := w.clk.NewTicker(wifiEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C():
			w.once()
		}
	}
}

// startWifi starts the sampler on the history's store; Close waits for it.
func (h *History) startWifi(dial netdsvc.Dial) {
	w := wifiSampler{clk: h.clk, add: h.st.AddWifiSamples,
		read: func(ctx context.Context) (netdsvc.WifiStatus, error) { return netdsvc.CallWifi(ctx, dial, h.clk) }}
	h.imports.Add(1)
	go w.run(h.stop, h.imports.Done)
}

// wifiArea registers wifi.status, the station verbs and the client routes over nmb-netd.
func wifiArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := wifi.New(func(ctx context.Context) (any, error) { return netdsvc.CallWifi(ctx, dial, clk) },
			func(ctx context.Context, op string) (any, error) { return netdsvc.CallWifiOp(ctx, dial, clk, op) })
		if err != nil {
			return err
		}
		err = a.WithClient(wifi.Client{Audit: gp.Audit,
			Call: func(ctx context.Context, r wifi.ClientRequest) (any, error) {
				return netdsvc.CallWifiReq(ctx, dial, clk, netdsvc.WifiRequest{Op: r.Op, SSID: r.SSID, Pass: r.Pass, Hidden: r.Hidden, Open: r.Open, Save: r.Save})
			},
			Caps: func(ctx context.Context) (any, error) { return wifiCaps(ctx, dial, clk) }})
		if err != nil {
			return err
		}
		err = a.WithGuest(wifi.Client{Audit: gp.Audit, Call: func(ctx context.Context, r wifi.ClientRequest) (any, error) {
			return netdsvc.CallGuest(ctx, dial, clk, netdsvc.WifiRequest{Op: r.Op, SSID: r.SSID, Pass: r.Pass, Hidden: r.Hidden, Open: r.Open, Save: r.Save})
		}})
		if err != nil {
			return err
		}
		err = a.WithPortal(func(ctx context.Context, r wifi.PortalRequest) (any, []byte, error) {
			v, err := netdsvc.CallPortal(ctx, dial, clk, netdsvc.PortalRequest{Op: r.Op, Form: r.Form, Values: r.Values, Save: r.Save, On: r.On})
			page := v.HTML
			v.HTML = nil // the page goes only to the sandboxed frame
			return v, page, err
		}, gp.Audit)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// radioView is one interface's radio capabilities for wifi.capabilities.
type radioView struct {
	Iface string         `json:"iface"`
	Radio *nl80211.Radio `json:"radio"`
}

// wifiCaps is the capabilities of each wireless interface (Python's /api/wifi/capabilities).
func wifiCaps(ctx context.Context, dial netdsvc.Dial, clk clock.Clock) (any, error) {
	st, err := netdsvc.CallWifi(ctx, dial, clk)
	if err != nil {
		return nil, err
	}
	out := []radioView{}
	for _, x := range st.Ifaces {
		out = append(out, radioView{Iface: x.Name, Radio: x.Radio})
	}
	return map[string]any{"state": st.State, "radios": out}, nil
}
