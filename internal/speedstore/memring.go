package speedstore

// memBytes bounds the rows kept in process memory (round 2, F2): their encoded lines, at least
// the newest row whatever its size. Without the stick this is all the store keeps, and it is lost
// when nmbd stops (the status says so: results_store "memory").
const memBytes = 24 << 10

// memRow is one kept row and the length of its line.
type memRow struct {
	row  Row
	size int
}

// memRing is the rows in memory, oldest first, bounded by the bytes of their lines.
type memRing struct {
	rows  []memRow
	bytes int
	max   int
}

func newMemRing(limit int) *memRing { return &memRing{max: limit} }

// add keeps the row and drops the oldest ones while the ring is over its bytes.
func (m *memRing) add(row Row, size int) {
	m.rows = append(m.rows, memRow{row: row, size: size})
	m.bytes += size
	for m.bytes > m.max && len(m.rows) > 1 {
		m.bytes -= m.rows[0].size
		m.rows[0] = memRow{}
		m.rows = m.rows[1:]
	}
}

// lastID is the newest id kept (0: none).
func (m *memRing) lastID() int64 {
	if len(m.rows) == 0 {
		return 0
	}
	return m.rows[len(m.rows)-1].row.ID
}

// page gives the rows with an id above after, oldest first, at most limit.
func (m *memRing) page(after int64, limit int) ([]Row, bool) {
	var out []Row
	for _, r := range m.rows {
		if r.row.ID <= after {
			continue
		}
		if len(out) == limit {
			return out, true
		}
		out = append(out, r.row)
	}
	return out, false
}

// all is every kept row, oldest first (a copy).
func (m *memRing) all() []Row {
	out := make([]Row, len(m.rows))
	for i, r := range m.rows {
		out[i] = r.row
	}
	return out
}

// setID changes the id of the i-th kept row (the renumbering when the stick comes).
func (m *memRing) setID(i int, id int64) { m.rows[i].row.ID = id }
