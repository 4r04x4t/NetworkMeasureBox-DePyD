package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// The one-time import of a Python NMB database (package C-02c; brief F-04b REQ-RM-0208). The
// Python box kept the same tables (target, ping_minute, outage, speedtest) with fewer columns.
// PyReader reads such a file read-only (never written, no WAL replay into it: OPEN_READONLY,
// no link followed); the store writes its rows in batches below the floor, each batch idempotent
// (a minute keyed by target and time, a run by its time, engine, status, server and speeds (Python wrote one cycle time for several runs), an outage by its start), and
// at the end MarkPythonImported writes an import row, after which a second import is refused.

// PyTarget is one target of the Python file.
type PyTarget struct {
	ID                int64
	Addr, Label, Role string
}

// PyMinute is one Python minute row; Target is the Python file's target id.
type PyMinute struct {
	Target, TS, Sent, Lost              int64
	RTTMin, RTTAvg, RTTMax, RTTP95, Jit store.Opt[int64]
}

// PyOutage is one closed Python outage (the Python schema had no cause code: the text is kept and
// the code given when it is one of the known texts).
type PyOutage struct {
	Start, End int64
	Cause      string
	Setup      store.Setup
}

// PyReader is an open Python database.
type PyReader struct {
	c      *sq.Conn
	speedQ string
}

// pyTables are the tables and the columns the import needs.
var pyTables = map[string][]string{
	"target":      {"id", "addr", "label", "role"},
	"ping_minute": {"ts", "target_id", "sent", "lost", "rtt_min", "rtt_avg", "rtt_max", "rtt_p95", "jitter_us"},
	"outage":      {"start_ts", "end_ts", "cause", "box_mode", "uplink_kind", "isp_path", "setup_source"},
	"speedtest":   {"id", "ts", "trigger", "status", "engine"},
}

// OpenPython opens path read-only and checks its tables; a file that is not a regular file or not a
// Python NMB database is refused.
func OpenPython(path string) (*PyReader, error) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, store.Invalid("python_file")
	}
	c, err := sq.OpenFlags(path, sq.OPEN_READONLY|sq.OPEN_NOFOLLOW)
	if err != nil {
		return nil, store.Invalid("python_file")
	}
	for _, d := range dbConfigs() {
		if _, err := c.Config(d.op, d.on); err != nil {
			_ = c.Close()
			return nil, store.Invalid("python_file")
		}
	}
	if err := c.Exec("PRAGMA query_only=1"); err != nil {
		_ = c.Close()
		return nil, store.Invalid("python_file")
	}
	r := &PyReader{c: c}
	have := map[string]map[string]bool{}
	for t := range pyTables {
		cols, err := r.columns(t)
		if err != nil {
			_ = c.Close()
			return nil, err
		}
		have[t] = cols
	}
	for t, need := range pyTables {
		for _, col := range need {
			if !have[t][col] {
				_ = c.Close()
				return nil, store.Invalid("python_file")
			}
		}
	}
	sel := make([]string, len(speedCols))
	for i, col := range speedCols {
		if have["speedtest"][col] {
			sel[i] = col
		} else {
			sel[i] = "NULL"
		}
	}
	r.speedQ = "SELECT " + strings.Join(sel, ", ") + " FROM speedtest WHERE id > ? ORDER BY id LIMIT ?"
	return r, nil
}

// Close closes the file.
func (r *PyReader) Close() error { return r.c.Close() }

func (r *PyReader) columns(table string) (map[string]bool, error) {
	st, _, err := r.c.Prepare("SELECT name FROM pragma_table_info(?)")
	if err != nil {
		return nil, store.Invalid("python_file")
	}
	defer func() { _ = st.Close() }()
	if err := st.BindText(1, table); err != nil {
		return nil, store.Invalid("python_file")
	}
	out := map[string]bool{}
	for st.Step() {
		out[st.ColumnText(0)] = true
	}
	if len(out) == 0 || st.Err() != nil {
		return nil, store.Invalid("python_file")
	}
	return out, nil
}

func (r *PyReader) query(q string, row func(*sq.Stmt), args ...any) error {
	st, _, err := r.c.Prepare(q)
	if err != nil {
		return fmt.Errorf("python file: %w", err)
	}
	defer func() { _ = st.Close() }()
	for i, a := range args {
		if err := st.BindInt64(i+1, a.(int64)); err != nil {
			return err
		}
	}
	for st.Step() {
		row(st)
	}
	return st.Err()
}

// Targets are the file's targets (at most MaxPage).
func (r *PyReader) Targets() ([]PyTarget, error) {
	var out []PyTarget
	err := r.query("SELECT id, addr, coalesce(label, ''), coalesce(role, '') FROM target ORDER BY id LIMIT ?", func(st *sq.Stmt) {
		out = append(out, PyTarget{ID: st.ColumnInt64(0), Addr: st.ColumnText(1), Label: st.ColumnText(2), Role: st.ColumnText(3)})
	}, int64(store.MaxPage))
	return out, err
}

// Minutes are the minutes after (ts, target) in that order, limit at most.
func (r *PyReader) Minutes(afterTS, afterTarget int64, limit int) ([]PyMinute, error) {
	var out []PyMinute
	err := r.query("SELECT ts, target_id, sent, lost, rtt_min, rtt_avg, rtt_max, rtt_p95, jitter_us FROM ping_minute "+
		"WHERE ts > ?1 OR (ts = ?1 AND target_id > ?2) ORDER BY ts, target_id LIMIT ?3", func(st *sq.Stmt) {
		out = append(out, PyMinute{TS: st.ColumnInt64(0), Target: st.ColumnInt64(1), Sent: st.ColumnInt64(2), Lost: st.ColumnInt64(3),
			RTTMin: optInt(st, 4), RTTAvg: optInt(st, 5), RTTMax: optInt(st, 6), RTTP95: optInt(st, 7), Jit: optInt(st, 8)})
	}, afterTS, afterTarget, int64(limit))
	return out, err
}

// Outages are the closed outages (the file's outage table is small: at most MaxPage x 4).
func (r *PyReader) Outages() ([]PyOutage, error) {
	var out []PyOutage
	err := r.query("SELECT start_ts, end_ts, coalesce(cause, ''), box_mode, uplink_kind, isp_path, setup_source FROM outage "+
		"WHERE end_ts IS NOT NULL ORDER BY start_ts LIMIT ?", func(st *sq.Stmt) {
		out = append(out, PyOutage{Start: st.ColumnInt64(0), End: st.ColumnInt64(1), Cause: st.ColumnText(2),
			Setup: store.Setup{BoxMode: optText(st, 3), UplinkKind: optText(st, 4), ISPPath: optText(st, 5), SetupSource: optText(st, 6)}})
	}, int64(store.MaxPage*4))
	return out, err
}

// Speeds are the runs with a Python id above after, limit at most, in the store's row form (id is
// the Python id; the store gives its own).
func (r *PyReader) Speeds(after int64, limit int) ([]store.Speedtest, error) {
	var out []store.Speedtest
	err := r.query(r.speedQ, func(st *sq.Stmt) { out = append(out, scanSpeed(st)) }, after, int64(limit))
	return out, err
}

// PyBatch is one batch of rows to import; Targets maps the file's target ids to the store's.
type PyBatch struct {
	Floor   int64
	Targets map[int64]int64
	Minutes []PyMinute
	Outages []PyOutage
	Speeds  []store.Speedtest
}

// PyCounts are what a batch (or the whole import) did.
type PyCounts struct {
	Minutes, Outages, Speeds int64
	Skipped                  int64 // already there, at or above the floor, or of a target not mapped
	Refused                  int64 // rows the store's checks refuse (for example engine "all")
}

const (
	selPyImported = "SELECT count(*) FROM schema_history WHERE detail LIKE '%\"import\":\"python\"%'"
	insPyMinute   = "INSERT OR IGNORE INTO ping_minute(ts, target_id, sent, lost, rtt_min, rtt_avg, rtt_max, rtt_p95, jitter_us) " +
		"VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)"
	insPyOutage = "INSERT INTO outage(id, start_ts, end_ts, cause, box_mode, uplink_kind, isp_path, setup_source, cause_code, " +
		"duration_ms, duration_source) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)"
	selPyOutage = "SELECT count(*) FROM outage WHERE start_ts = ?"
	selPySpeed  = "SELECT count(*) FROM speedtest WHERE ts = ? AND engine = ? AND status = ? AND down_bps IS ? AND up_bps IS ? AND server_name IS ?"
)

// ErrImported means the Python database was imported before.
var ErrImported = errors.New("store/sqlite: the Python database was imported already")

// PythonFloor is the time below which Python rows are imported: the floor the file history's
// import set (the native box's first minute), else now. A box that already holds an import row
// of a Python database answers ErrImported.
func (s *Store) PythonFloor(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := s.read(ctx, func(r *stmts) error {
		_, err := r.one(selPyImported, func(q *sq.Stmt) error { n = q.ColumnInt64(0); return nil })
		return err
	})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, ErrImported
	}
	s.roll.mu.Lock()
	floor := s.roll.floor
	s.roll.mu.Unlock()
	if floor <= 0 || floor > store.MS(now) {
		floor = store.MS(now) / minuteMS * minuteMS
	}
	return floor, nil
}

func causeCode(text string) store.Opt[string] {
	for code, t := range store.OutageCauseText {
		if t == text || code == text {
			return store.Some(code)
		}
	}
	return store.None[string]()
}

// ImportPythonBatch writes one batch in one transaction; rows at or above the floor and rows
// that are already there are skipped.
func (s *Store) ImportPythonBatch(ctx context.Context, b PyBatch) (PyCounts, error) {
	var c PyCounts
	if s.mode != ModeLive || s.readOnly {
		return c, errors.New("store/sqlite: import needs a writable store")
	}
	if len(b.Minutes)+len(b.Outages)+len(b.Speeds) > ImportMax {
		return c, errors.New("store/sqlite: import batch too large")
	}
	speeds := pySpeeds(b, &c)
	err := s.write(ctx, len(b.Minutes)+len(b.Outages)+len(speeds)+1, func(w *wtx) error {
		var k PyCounts
		k.Skipped, k.Refused = c.Skipped, c.Refused
		if err := w.pyMinutes(b, &k); err != nil {
			return err
		}
		if err := w.pyOutages(b, &k); err != nil {
			return err
		}
		if err := w.pySpeeds(speeds, &k); err != nil {
			return err
		}
		c = k
		return nil
	})
	return c, err
}

// pySpeeds are the batch's speed tests below the floor that the store accepts, normalized; a
// raw text the store refuses is dropped and the run kept. c counts the skipped and refused.
func pySpeeds(b PyBatch, c *PyCounts) []store.Speedtest {
	speeds := make([]store.Speedtest, 0, len(b.Speeds))
	for _, x := range b.Speeds {
		if store.MS(x.TS) >= b.Floor {
			c.Skipped++
			continue
		}
		n, err := store.NormalizeSpeedtest(x)
		if err != nil && x.RawJSON != nil {
			x.RawJSON = nil // Python kept some engines' whole output here: the run is kept, the text not
			n, err = store.NormalizeSpeedtest(x)
		}
		if err != nil {
			c.Refused++
			continue
		}
		speeds = append(speeds, n)
	}
	return speeds
}

// pyMinutes writes the batch's minutes of mapped targets below the floor.
func (w *wtx) pyMinutes(b PyBatch, k *PyCounts) error {
	for _, m := range b.Minutes {
		id, ok := b.Targets[m.Target]
		if !ok || m.TS >= b.Floor || m.Sent < 0 || m.Lost < 0 || m.Lost > m.Sent {
			k.Skipped++
			continue
		}
		n, err := w.s.exec(insPyMinute, m.TS, id, m.Sent, m.Lost, m.RTTMin.Arg(), m.RTTAvg.Arg(), m.RTTMax.Arg(), m.RTTP95.Arg(), m.Jit.Arg())
		if err != nil {
			return err
		}
		if n == 0 {
			k.Skipped++
		} else {
			k.Minutes++
		}
	}
	return nil
}

// pyOutages writes the batch's valid outages below the floor that are not there yet.
func (w *wtx) pyOutages(b PyBatch, k *PyCounts) error {
	for _, o := range b.Outages {
		if o.Start >= b.Floor || o.End < o.Start || store.CheckSetup(o.Setup) != nil {
			k.Skipped++
			continue
		}
		have, err := w.count(selPyOutage, o.Start)
		if err != nil {
			return err
		}
		if have > 0 {
			k.Skipped++
			continue
		}
		if err := w.insertPyOutage(o); err != nil {
			return err
		}
		k.Outages++
	}
	return nil
}

// maxPyCause bounds the cause text taken from Python.
const maxPyCause = 200

// insertPyOutage writes one Python outage with a new id.
func (w *wtx) insertPyOutage(o PyOutage) error {
	id, err := w.nextID("outage")
	if err != nil {
		return err
	}
	cause := o.Cause
	if len(cause) > maxPyCause {
		cause = cause[:maxPyCause]
	}
	_, err = w.s.exec(insPyOutage, id, o.Start, o.End, cause, o.Setup.BoxMode.Arg(), o.Setup.UplinkKind.Arg(),
		o.Setup.ISPPath.Arg(), o.Setup.SetupSource.Arg(), causeCode(o.Cause).Arg(), o.End-o.Start)
	return err
}

// pySpeeds writes the speed tests that are not there yet.
func (w *wtx) pySpeeds(speeds []store.Speedtest, k *PyCounts) error {
	for _, x := range speeds {
		have, err := w.count(selPySpeed, store.MS(x.TS), x.Engine, x.Status, x.DownBps.Arg(), x.UpBps.Arg(), x.ServerName.Arg())
		if err != nil {
			return err
		}
		if have > 0 {
			k.Skipped++
			continue
		}
		if err := w.importSpeeds([]store.Speedtest{x}); err != nil {
			return err
		}
		k.Speeds++
	}
	return nil
}

// count runs a SELECT count(*) query.
func (w *wtx) count(query string, args ...any) (int64, error) {
	var n int64
	_, err := w.s.one(query, func(q *sq.Stmt) error { n = q.ColumnInt64(0); return nil }, args...)
	return n, err
}

// MarkPythonImported writes the import row (rollup_floor = floor, the counts) and raises the
// floor; a later import is refused.
func (s *Store) MarkPythonImported(ctx context.Context, floor int64, total PyCounts) error {
	detail, _ := json.Marshal(map[string]any{"import": "python", "rollup_floor": floor, "minutes": total.Minutes,
		"outages": total.Outages, "speeds": total.Speeds, "skipped": total.Skipped, "refused": total.Refused})
	err := s.write(ctx, 1, func(w *wtx) error {
		var n int64
		if _, err := w.s.one(selPyImported, func(q *sq.Stmt) error { n = q.ColumnInt64(0); return nil }); err != nil {
			return err
		}
		if n > 0 {
			return ErrImported
		}
		_, err := w.s.exec("INSERT INTO schema_history(ts, from_version, to_version, from_app, nmb_version, detail) "+
			"VALUES(?, ?, ?, 'python', NULL, ?)", store.MS(s.clk.Wall()), int64(SchemaVersion), int64(SchemaVersion), string(detail))
		return err
	})
	if err == nil {
		s.roll.raiseFloor(floor)
	}
	return err
}
