package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// The one-time import of the file history (package S-02x; orchestrator 2026-12-03): the minute
// summaries, closed outages and speed rows the daemon kept in files before the switch go into
// the database once, below a floor. The floor is written as rollup_floor in an import row of
// schema_history, so Rollup never recomputes (and so never replaces) an imported minute; a
// second call finds the row and does nothing.

// ImportMinute is one imported minute of one target (a minute file line).
type ImportMinute struct {
	TargetID int64
	TS       time.Time // the minute's start
	Sent     int64
	Lost     int64
	RTTMin   store.Opt[int64] // µs
	RTTAvg   store.Opt[int64]
	RTTMax   store.Opt[int64]
	RTTP95   store.Opt[int64]
	JitterUs store.Opt[int64]
}

// Import is the file history to import. Rows at or above Floor are left out.
type Import struct {
	Floor   time.Time
	Minutes []ImportMinute
	Outages []store.Outage // closed ones only; an open one is left out
	Speeds  []store.Speedtest
}

// ImportMax bounds the rows of one import (the file history is bounded far below it).
const ImportMax = 1 << 20

const (
	selImported = "SELECT count(*) FROM schema_history WHERE detail LIKE '%\"import\"%'"
	insMinuteIm = "INSERT OR IGNORE INTO ping_minute(ts, target_id, sent, lost, rtt_min, rtt_avg, rtt_max, rtt_p95, jitter_us) " +
		"VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)"
	insOutageIm = "INSERT INTO outage(id, start_ts, end_ts, cause, box_mode, uplink_kind, isp_path, setup_source, cause_code, " +
		"duration_ms, duration_source) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
)

// Imported says whether the file history was imported already.
func (s *Store) Imported(ctx context.Context) (bool, error) {
	var n int64
	err := s.read(ctx, func(r *stmts) error {
		_, err := r.one(selImported, func(q *sq.Stmt) error { n = q.ColumnInt64(0); return nil })
		return err
	})
	return n > 0, err
}

// ImportFiles writes im in one transaction, once: it returns false when an import row exists.
func (s *Store) ImportFiles(ctx context.Context, im Import) (bool, error) {
	if s.mode != ModeLive || s.readOnly {
		return false, errors.New("store/sqlite: import needs a writable store")
	}
	if len(im.Minutes)+len(im.Outages)+len(im.Speeds) > ImportMax {
		return false, errors.New("store/sqlite: import too large")
	}
	floor := store.MS(im.Floor)
	speeds := importableSpeeds(im.Speeds, floor)
	done := false
	detail, _ := json.Marshal(map[string]any{"import": "files", "rollup_floor": floor})
	err := s.write(ctx, len(im.Minutes)+len(im.Outages)+len(speeds)+1, func(w *wtx) error {
		var n int64
		if _, err := w.s.one(selImported, func(q *sq.Stmt) error { n = q.ColumnInt64(0); return nil }); err != nil || n > 0 {
			return err
		}
		if err := w.importMinutes(im.Minutes, floor); err != nil {
			return err
		}
		if err := w.importOutages(im.Outages, floor); err != nil {
			return err
		}
		if err := w.importSpeeds(speeds); err != nil {
			return err
		}
		if _, err := w.s.exec("INSERT INTO schema_history(ts, from_version, to_version, from_app, nmb_version, detail) "+
			"VALUES(?, ?, ?, 'native', ?, ?)", store.MS(s.clk.Wall()), int64(SchemaVersion), int64(SchemaVersion),
			nil, string(detail)); err != nil {
			return err
		}
		done = true
		return nil
	})
	if err == nil && done {
		s.roll.raiseFloor(floor)
	}
	return done, err
}

// importableSpeeds are the speed tests below floor that the store accepts, normalized.
func importableSpeeds(xs []store.Speedtest, floor int64) []store.Speedtest {
	speeds := make([]store.Speedtest, 0, len(xs))
	for _, x := range xs {
		if store.MS(x.TS) >= floor {
			continue
		}
		n, err := store.NormalizeSpeedtest(x)
		if err != nil {
			continue // a row the store refuses is not imported
		}
		speeds = append(speeds, n)
	}
	return speeds
}

// importMinutes writes the file minutes below floor.
func (w *wtx) importMinutes(ms []ImportMinute, floor int64) error {
	for _, m := range ms {
		if store.MS(m.TS) >= floor {
			continue
		}
		if _, err := w.s.exec(insMinuteIm, store.MS(m.TS), m.TargetID, m.Sent, m.Lost, m.RTTMin.Arg(), m.RTTAvg.Arg(),
			m.RTTMax.Arg(), m.RTTP95.Arg(), m.JitterUs.Arg()); err != nil {
			return err
		}
	}
	return nil
}

// importOutages writes the closed, valid file outages that start below floor.
func (w *wtx) importOutages(outs []store.Outage, floor int64) error {
	for _, o := range outs {
		end, closed := o.End.Get()
		code, _ := o.CauseCode.Get()
		if !closed || store.MS(o.Start) >= floor || store.OutageCause.Check(code) != nil || store.CheckSetup(o.Setup) != nil {
			continue
		}
		id, err := w.nextID("outage")
		if err != nil {
			return err
		}
		if _, err := w.s.exec(insOutageIm, id, store.MS(o.Start), store.MS(end), store.OutageCauseText[code],
			o.Setup.BoxMode.Arg(), o.Setup.UplinkKind.Arg(), o.Setup.ISPPath.Arg(), o.Setup.SetupSource.Arg(), code,
			o.DurationMS.Arg(), o.DurationSource.Arg()); err != nil {
			return err
		}
	}
	return nil
}

// importSpeeds writes the speed tests with new ids.
func (w *wtx) importSpeeds(speeds []store.Speedtest) error {
	for _, x := range speeds {
		id, err := w.nextID("speedtest")
		if err != nil {
			return err
		}
		x.ID = id
		if _, err := w.s.exec(insSpeed, speedArgs(x)...); err != nil {
			return err
		}
	}
	return nil
}
