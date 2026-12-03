package sqlite

import (
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

func null(st *sq.Stmt, col int) bool { return st.ColumnType(col) == sq.NULL }

func optInt(st *sq.Stmt, col int) store.Opt[int64] {
	if null(st, col) {
		return store.None[int64]()
	}
	return store.Some(st.ColumnInt64(col))
}

func optFloat(st *sq.Stmt, col int) store.Opt[float64] {
	if null(st, col) {
		return store.None[float64]()
	}
	return store.Some(st.ColumnFloat(col))
}

func optText(st *sq.Stmt, col int) store.Opt[string] {
	if null(st, col) {
		return store.None[string]()
	}
	return store.Some(st.ColumnText(col))
}

func optTime(st *sq.Stmt, col int) store.Opt[time.Time] {
	if null(st, col) {
		return store.None[time.Time]()
	}
	return store.Some(store.FromMS(st.ColumnInt64(col)))
}

func optBool(st *sq.Stmt, col int) store.Opt[bool] {
	if null(st, col) {
		return store.None[bool]()
	}
	return store.Some(st.ColumnInt64(col) != 0)
}

func rawBytes(st *sq.Stmt, col int) []byte {
	if null(st, col) {
		return nil
	}
	return append([]byte{}, st.ColumnRawText(col)...)
}

func tsArg(o store.Opt[time.Time]) any {
	if v, ok := o.Get(); ok {
		return store.MS(v)
	}
	return nil
}

func boolArg(o store.Opt[bool]) any {
	if v, ok := o.Get(); ok {
		if v {
			return int64(1)
		}
		return int64(0)
	}
	return nil
}
