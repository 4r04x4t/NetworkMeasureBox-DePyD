//go:build !router

package fulld

import (
	"context"
	"slices"

	"nmb/internal/report/llmbundle"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// llmEventKinds are the events the summary lists besides every warn and crit one: outages,
// the box's own actions and mode changes, so that an outage can be compared with them.
func llmEventKinds() []string {
	return []string{"outage_start", "outage_end", "mode_change", "mode_change_failed", "mode_setting_changed",
		"own_action_start", "own_action_end", "uplink_usb_fallback", "uplink_usb_fallback_end", "pppoe_auth_refused",
		"dns_fallback_activated", "dns_restored", "link_down", "link_up"}
}

// llmEvents keeps the newest llmMaxEvents events of the past week that the summary lists.
func llmEvents(ctx context.Context, db *sqlite.Store, h *llmbundle.History, _, to int64) error {
	var cur store.Cursor
	kinds := llmEventKinds()
	var all []llmbundle.Event
	for range llmPages {
		p, err := db.Events(ctx, llmTime(to-llmEventsBack.Milliseconds()), llmTime(to), cur, store.MaxPage)
		if err != nil {
			return err
		}
		for _, e := range p.Rows {
			if e.Severity == "warn" || e.Severity == "crit" || slices.Contains(kinds, e.Kind) {
				all = append(all, llmbundle.Event{TS: store.MS(e.TS), Severity: e.Severity, Source: e.Source, Kind: e.Kind, Detail: e.Detail.Or("")})
			}
		}
		if cur = p.Next; cur == "" {
			break
		}
	}
	slices.Reverse(all)
	h.Events = all[:min(len(all), llmMaxEvents)]
	return nil
}

// llmSetups keeps the window's network states and the newest one before it (in force at its start).
func llmSetups(ctx context.Context, db *sqlite.Store, h *llmbundle.History, from, to int64) error {
	var cur store.Cursor
	var before *llmbundle.SetupRow
	for range llmPages {
		p, err := db.Timeline(ctx, llmTime(0), llmTime(to), cur, store.MaxPage)
		if err != nil {
			return err
		}
		for _, n := range p.Rows {
			r := llmbundle.SetupRow{TS: store.MS(n.TS), Mode: n.BoxMode.Or(""), Iface: n.Iface.Or(""), Uplink: n.UplinkKind.Or(""),
				ISPPath: n.ISPPath.Or(""), Source: n.Source}
			if r.TS < from {
				before = &r
				continue
			}
			h.Setups = append(h.Setups, r)
		}
		if cur = p.Next; cur == "" {
			break
		}
	}
	if before != nil {
		h.Setups = append([]llmbundle.SetupRow{*before}, h.Setups...)
	}
	return nil
}

func llmSpeeds(ctx context.Context, db *sqlite.Store, h *llmbundle.History, _, to int64) error {
	rows, err := speedRows(ctx, db, to-llmSpeedBack.Milliseconds(), to)
	h.Speeds = rows
	return err
}

func llmWifi(ctx context.Context, db *sqlite.Store, h *llmbundle.History, from, to int64) error {
	rows, err := db.WifiSamples(ctx, llmTime(from), llmTime(to), llmWifiRows)
	for _, w := range rows {
		h.Wifi = append(h.Wifi, llmbundle.WifiSample{TS: store.MS(w.TS), Iface: w.Iface, SignalDBm: w.SignalDBm,
			TxKbps: ptrOf(w.TxKbps), RxKbps: ptrOf(w.RxKbps), FreqMHz: ptrOf(w.FreqMHz)})
	}
	return err
}

func llmKV(ctx context.Context, db *sqlite.Store, h *llmbundle.History, _, _ int64) error {
	var err error
	if h.ActiveMode, _, _, err = db.GetKV(ctx, store.KeyActiveMode); err != nil {
		return err
	}
	h.Visibility, _, _, err = db.GetKV(ctx, store.KeyTrafficVisibility)
	return err
}
