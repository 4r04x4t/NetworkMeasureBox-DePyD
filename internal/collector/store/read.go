//go:build !router

package store

import (
	"strings"

	sq "github.com/ncruces/go-sqlite3"
)

// Read side of the store for the owner's pages (brief S-13 5.6). Every read holds the store's
// lock only for one bounded page of rows, so a slow client never holds a read open.

// Page sizes.
const (
	MaxBoxList  = 500
	MaxSpeedRow = 500
	CSVPage     = 1000
)

// Cell is one stored value as it came out of SQLite: Null for NULL.
type Cell struct {
	Null   bool
	Text   string // the value as SQLite's text form
	Num    float64
	Number bool // an INTEGER or a REAL, not a text
	Int    bool // an INTEGER (Num holds it exactly up to 2^53)
}

// BoxRow is one line of the box list.
type BoxRow struct {
	UID, Name, Case, ISP, Account, Token, Version string
	LastSeen                                      int64
	Speedtests                                    int64
}

// SpeedFilter narrows the speed rows of one box. Zero values do not filter.
type SpeedFilter struct {
	Engine string
	Failed int8  // 1: only rows with an error, -1: only rows without one
	From   int64 // ts at least (ms UTC)
	Until  int64 // ts below (ms UTC)
}

// SpeedRow is one speed test as the pages show it.
type SpeedRow struct {
	TS, Received          Cell
	Engine, Status, Error Cell
	Down, Up, Ping        Cell
	Server                Cell
}

const (
	sqlBoxSelect = "SELECT b.box_uid, b.box_name, b.case_id, b.isp_name, b.account_id, b.token_name, b.app_version, " +
		"b.last_seen, (SELECT count(*) FROM speedtest s WHERE s.box_uid = b.box_uid) FROM box b "
	sqlBoxOne  = sqlBoxSelect + "WHERE b.box_uid = ?"
	sqlBoxList = sqlBoxSelect + "WHERE ?1 = '' OR b.box_uid LIKE ?2 ESCAPE '\\' OR b.box_name LIKE ?2 ESCAPE '\\' OR b.case_id LIKE ?2 ESCAPE '\\' " +
		"OR b.account_id LIKE ?2 ESCAPE '\\' OR b.isp_name LIKE ?2 ESCAPE '\\' " +
		"OR b.box_uid IN (SELECT box_uid FROM box_case WHERE case_id LIKE ?2 ESCAPE '\\') " +
		"ORDER BY b.last_seen DESC LIMIT ?3"
	sqlSpeedList = "SELECT ts, received, engine, status, error, down_bps, up_bps, ping_us, server_name FROM speedtest " +
		"WHERE box_uid = ?1 AND (?2 = '' OR engine = ?2) AND (?3 = 0 OR (?3 = 1) = (ifnull(error, '') <> '')) " +
		"AND (?4 = 0 OR ts >= ?4) AND (?5 = 0 OR ts < ?5) " +
		"ORDER BY ifnull(received, ts) DESC, ts DESC LIMIT ?6"
	sqlEngines = "SELECT DISTINCT engine FROM speedtest WHERE box_uid = ? AND engine IS NOT NULL ORDER BY engine LIMIT 32"
	sqlCSV     = "SELECT box_uid, " + speedColumns + " FROM speedtest WHERE box_uid = ?1 " +
		"AND (ifnull(ts, -9223372036854775808), src_id) > (?2, ?3) ORDER BY ifnull(ts, -9223372036854775808), src_id LIMIT ?4"
)

// likeArg is q as a LIKE pattern for "contains", with % and _ taken literally.
func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// Boxes lists the boxes whose id, name, case number, customer number or provider holds q.
func (s *Store) Boxes(q string, limit int64) ([]BoxRow, error) {
	limit = min(max(limit, 1), MaxBoxList)
	var out []BoxRow
	err := s.query(sqlBoxList, []any{q, likeArg(q), limit}, func(st *sq.Stmt) { out = append(out, boxRow(st)) })
	return out, err
}

func boxRow(st *sq.Stmt) BoxRow {
	return BoxRow{UID: st.ColumnText(0), Name: st.ColumnText(1), Case: st.ColumnText(2), ISP: st.ColumnText(3),
		Account: st.ColumnText(4), Token: st.ColumnText(5), Version: st.ColumnText(6), LastSeen: st.ColumnInt64(7),
		Speedtests: st.ColumnInt64(8)}
}

// Box gives the list line of one box; false when there is none.
func (s *Store) Box(uid string) (BoxRow, bool, error) {
	var out []BoxRow
	err := s.query(sqlBoxOne, []any{uid}, func(st *sq.Stmt) { out = append(out, boxRow(st)) })
	if err != nil || len(out) == 0 {
		return BoxRow{}, false, err
	}
	return out[0], true, nil
}

// Speedtests are the box's speed rows that pass f, the newest received first.
func (s *Store) Speedtests(uid string, f SpeedFilter, limit int64) ([]SpeedRow, error) {
	limit = min(max(limit, 1), MaxSpeedRow)
	var out []SpeedRow
	err := s.query(sqlSpeedList, []any{uid, f.Engine, int64(f.Failed), f.From, f.Until, limit}, func(st *sq.Stmt) {
		out = append(out, SpeedRow{TS: cell(st, 0), Received: cell(st, 1), Engine: cell(st, 2), Status: cell(st, 3),
			Error: cell(st, 4), Down: cell(st, 5), Up: cell(st, 6), Ping: cell(st, 7), Server: cell(st, 8)})
	})
	return out, err
}

// Engines are the engine names of the box's rows (at most 32), for the filter's choice.
func (s *Store) Engines(uid string) ([]string, error) {
	var out []string
	err := s.query(sqlEngines, []any{uid}, func(st *sq.Stmt) { out = append(out, st.ColumnText(0)) })
	return out, err
}

// CSVCursor is where the next CSV page starts.
type CSVCursor struct {
	TS, ID int64
	Done   bool
}

// FirstCSV is the cursor of the first page.
func FirstCSV() CSVCursor { return CSVCursor{TS: -1 << 63, ID: -1 << 63} }

// CSVPageOf gives up to CSVPage rows (box_uid and Python's 32 speed columns, Python's order:
// by ts, then id) after c, and the cursor after them.
func (s *Store) CSVPageOf(uid string, c CSVCursor) ([][]Cell, CSVCursor, error) {
	var out [][]Cell
	next := c
	err := s.query(sqlCSV, []any{uid, c.TS, c.ID, int64(CSVPage)}, func(st *sq.Stmt) {
		row := make([]Cell, st.ColumnCount())
		for i := range row {
			row[i] = cell(st, i)
		}
		next.ID = st.ColumnInt64(1)
		next.TS = -1 << 63
		if !row[2].Null {
			next.TS = st.ColumnInt64(2)
		}
		out = append(out, row)
	})
	next.Done = len(out) < CSVPage
	return out, next, err
}

func cell(st *sq.Stmt, i int) Cell {
	switch st.ColumnType(i) {
	case sq.NULL:
		return Cell{Null: true}
	case sq.INTEGER:
		return Cell{Text: st.ColumnText(i), Num: float64(st.ColumnInt64(i)), Number: true, Int: true}
	case sq.FLOAT:
		return Cell{Text: st.ColumnText(i), Num: st.ColumnFloat(i), Number: true}
	}
	return Cell{Text: st.ColumnText(i)}
}

// query runs a read under the store's lock and calls fn for each row.
func (s *Store) query(sql string, args []any, fn func(*sq.Stmt)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queryLocked(sql, args, fn)
}

// queryLocked is query for a caller that holds s.mu.
func (s *Store) queryLocked(sql string, args []any, fn func(*sq.Stmt)) error {
	st, err := s.prep(sql)
	if err != nil {
		return err
	}
	if err := bindAll(st, args); err != nil {
		return err
	}
	defer func() { _ = st.Reset() }()
	for st.Step() {
		fn(st)
	}
	return st.Err()
}
