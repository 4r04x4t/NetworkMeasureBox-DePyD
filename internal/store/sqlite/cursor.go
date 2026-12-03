package sqlite

import (
	"strconv"
	"strings"

	"nmb/internal/store"
)

// A cursor is the keyset position of the last row of a page: up to two decimal int64 values
// joined by '.' (F-04.md b.13: opaque to callers). Anything else is ErrInvalid.
func encodeCursor(a ...int64) store.Cursor {
	parts := make([]string, len(a))
	for i, v := range a {
		parts[i] = strconv.FormatInt(v, 10)
	}
	return store.Cursor(strings.Join(parts, "."))
}

// decodeCursor reads a cursor of n values; "" is the first page (ok false).
func decodeCursor(c store.Cursor, n int) (vals []int64, ok bool, err error) {
	if c == "" {
		return make([]int64, n), false, nil
	}
	parts := strings.Split(string(c), ".")
	if len(parts) != n || len(c) > 64 {
		return nil, false, store.Invalid("cursor")
	}
	vals = make([]int64, n)
	for i, p := range parts {
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil || strconv.FormatInt(v, 10) != p {
			return nil, false, store.Invalid("cursor")
		}
		vals[i] = v
	}
	return vals, true, nil
}

// pageOf cuts rows to limit and gives the next cursor from the last row kept; the queries ask
// for limit+1 rows so the last page has no cursor.
func pageOf[T any](rows []T, limit int, key func(T) store.Cursor) store.Page[T] {
	if len(rows) <= limit {
		return store.Page[T]{Rows: rows}
	}
	rows = rows[:limit]
	return store.Page[T]{Rows: rows, Next: key(rows[len(rows)-1])}
}
