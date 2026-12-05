package sqlite

import (
	"context"
	"slices"
	"time"

	"nmb/internal/store"
)

// The owner's purge (package BOTP, the bot's /purge N): the measured rows older than N days go
// at once, through the prune's own slice delete. Events, alerts, own actions and the setup
// history (network_state, time_zone_history) are the box's evidence and stay; an open outage
// stays.

// Bounds of a purge's days.
const (
	PurgeMinDays = 1
	PurgeMaxDays = 3650
)

// measuredTables are the tables a purge empties below its horizon.
func measuredTables() []string {
	return []string{"ping_sample", "iface_stat", "wifi_sample", "ping_minute", "speedtest", "port_check", "outage", "ooni_measurement"}
}

// Purge deletes the measured rows older than days before now. Like Prune it never reads the
// wall clock: the caller passes now, and nothing is deleted when the clock is not synchronised
// (a wrong now would delete the wrong rows). days outside PurgeMinDays..PurgeMaxDays is refused.
func (s *Store) Purge(ctx context.Context, now time.Time, clockSynced bool, days int) (PruneResult, error) {
	out := PruneResult{}
	switch {
	case s.readOnly:
		return out, store.Refused("readonly", nil)
	case days < PurgeMinDays || days > PurgeMaxDays:
		return out, store.Refused("days", nil)
	case !clockSynced:
		return out, store.Refused("clock_unsynced", nil)
	}
	h := store.MS(now) - int64(days)*day.Milliseconds()
	var total int64
	for _, r := range retentions() {
		if !slices.Contains(measuredTables(), r.table) {
			continue
		}
		n, err := s.purgeTable(ctx, r, h)
		out[r.table], total = n, total+n
		if err != nil {
			return out, err
		}
	}
	s.eventCtx(ctx, "db_purged", "info", map[string]any{"days": days, "rows": total})
	if total > 0 {
		return out, s.vacuum(ctx)
	}
	return out, nil
}

// purgeTable deletes r's rows below h in slices, as pruneTable does.
func (s *Store) purgeTable(ctx context.Context, r retention, h int64) (int64, error) {
	var total int64
	for {
		var n int64
		err := s.mwrite(ctx, SliceRows, func(w *wtx) (err error) { n, err = deleteSlice(w.s, r, h); return err })
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			break
		}
		if err := s.checkpoint(ctx); err != nil {
			return total, err
		}
	}
	if r.table == "ping_sample" && total > 0 {
		s.roll.raiseFloor(h)
	}
	return total, nil
}
