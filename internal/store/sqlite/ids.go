package sqlite

import (
	"strconv"

	sq "github.com/ncruces/go-sqlite3"
)

// idTables are the tables whose ids are cursors and never come back (F-04b 3.3 point 7). Each
// has its query, built from these constant names only.
var idTables = map[string]string{}

func init() {
	for _, t := range []string{"speedtest", "event", "speedtest_correction", "outage", "network_state",
		"own_action", "port_check", "alert", "time_zone_history"} {
		idTables[t] = "SELECT max(coalesce((SELECT max(id) FROM " + t + "), 0), " +
			"coalesce((SELECT CAST(v AS INTEGER) FROM kv WHERE k = 'id_hw:" + t + "'), 0)) + 1"
	}
}

// nextID gives id = max(MAX(id), id_hw:<table>) + 1 inside the insert transaction and raises the
// high-water mark in the same transaction (F-04b 3.3 point 7; brief 2.3). It reads both each
// time, so a request rolled back to its savepoint leaves no gap in the memory of the writer.
func (w *wtx) nextID(table string) (int64, error) {
	q, ok := idTables[table]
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
