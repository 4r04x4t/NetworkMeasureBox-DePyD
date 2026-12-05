package logclient

import "time"

// IDMap is the API's id map of the compatibility view (F-04c 3.6.6): an id that rises by one for
// every record the merge takes from any process's ring, in merge order, kept in memory with the
// record; it starts at 1 when the API starts, and the answers carry that start as id_epoch.
type IDMap struct {
	epoch int64
	last  int64
	held  []mapped // the newest records, oldest first
	max   int
}

type mapped struct {
	id  int64
	rec Record
}

// IDMapMax is how many records the map keeps: the rings of the processes hold at most 5,000 lines
// each; the map keeps the newest 5,000 ids.
const IDMapMax = 5000

// NewIDMap starts a map at the API's start (epochMS, ms UTC).
func NewIDMap(epochMS int64) *IDMap { return &IDMap{epoch: epochMS, max: IDMapMax} }

// Add gives the next ids to records in merge order.
func (m *IDMap) Add(rs []Record) {
	for _, r := range rs {
		m.last++
		m.held = append(m.held, mapped{id: m.last, rec: r})
	}
	if over := len(m.held) - m.max; over > 0 {
		m.held = append([]mapped(nil), m.held[over:]...)
	}
}

// Answer is the compatibility answer: records, last_id (the highest id this answer gives up to:
// when limit stopped it, the id before the first one left out), id_epoch and lost.
type Answer struct {
	Records []Compat `json:"records"`
	LastID  int64    `json:"last_id"`
	IDEpoch int64    `json:"id_epoch"`
	Lost    bool     `json:"lost"`
}

// Since answers since_id = n of the caller's epoch: the records with id > n; an n of another
// epoch, above last_id or older than the oldest id still mapped gives the oldest records held with
// lost, never a duplicate or a silent gap. Without since_id the newest limit records. limit is
// the caller's (the API's query): below 0 it counts as 0, above the map's size as the map's size.
func (m *IDMap) Since(n int64, epoch int64, hasSince bool, limit int, loc *time.Location) Answer {
	limit = min(max(limit, 0), m.max)
	a := Answer{Records: []Compat{}, LastID: m.last, IDEpoch: m.epoch}
	from := 0
	switch {
	case !hasSince:
		from = max(len(m.held)-limit, 0)
	case epoch != m.epoch || n > m.last || len(m.held) > 0 && n < m.held[0].id-1:
		a.Lost = true
	default:
		for from < len(m.held) && m.held[from].id <= n {
			from++
		}
	}
	for _, h := range m.held[from:] {
		if len(a.Records) >= limit {
			a.LastID = h.id - 1 // the answer stops here: polling from last_id leaves no gap
			break
		}
		if c, err := ToCompat(h.rec, h.id, loc); err == nil {
			a.Records = append(a.Records, c)
		}
	}
	return a
}
