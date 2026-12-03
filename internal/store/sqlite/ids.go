package sqlite

import (
	"slices"
	"strconv"

	sq "github.com/ncruces/go-sqlite3"
)

// idTables are the tables whose ids are cursors and never come back (F-04b 3.3 point 7).
func idTables() []string {
	return []string{"speedtest", "event", "speedtest_correction", "outage", "network_state",
		"own_action", "port_check", "alert", "time_zone_history"}
}

// idQuery builds the id query of a table of idTables only, from these constant names.
func idQuery(table string) (string, bool) {
	if !slices.Contains(idTables(), table) {
		return "", false
	}
	return "SELECT max(coalesce((SELECT max(id) FROM " + table + "), 0), " +
		"coalesce((SELECT CAST(v AS INTEGER) FROM kv WHERE k = 'id_hw:" + table + "'), 0)) + 1", true
}

// nextID gives id = max(MAX(id), id_hw:<table>) + 1 inside the insert transaction and raises the
// high-water mark in the same transaction (F-04b 3.3 point 7; brief 2.3). It reads both each
// time, so a request rolled back to its savepoint leaves no gap in the memory of the writer.
func (w *wtx) nextID(table string) (int64, error) {
	q, ok := idQuery(table)
	if !ok {
		return 0, errUnknownTable
	}
	var id int64
	if _, err := w.s.one(q, func(st *sq.Stmt) error { id = st.ColumnInt64(0); return nil }); err != nil {
		return 0, err
	}
	_, err := w.s.exec(kvUpsert, "id_hw:"+table, strconv.FormatInt(id, 10), w.ms())
	return id, err
}

func (w *wtx) ms() int64 { return w.now.UnixMilli() }
