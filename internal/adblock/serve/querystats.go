//go:build !router

package serve

import (
	"cmp"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// Query statistics (package G4): the top names asked and blocked, the queries and blocked per hour
// of the last day, and the busiest clients. Memory is bounded: each name table keeps at most
// TopCap entries (pruned to the busier half when full), the client table ClientCap, the hours 24
// slots. A client is never kept as an address: it is an HMAC of the address under a key made
// at start and never written, so the page can tell clients apart but not name them. Nothing is
// written to disk; a restart starts empty.

// Bounds of the statistics.
const (
	TopCap    = 2000 // names kept per table
	ClientCap = 256  // client hashes kept
	TopShown  = 20   // rows in a report
	Hours     = 24
	hashBytes = 8
)

type hourSlot struct {
	hour             int64 // unix hour; 0: empty
	queries, blocked uint64
}

// QueryStats is safe for concurrent use; the zero value is not ready (NewQueryStats).
type QueryStats struct {
	mu      sync.Mutex
	key     [32]byte
	asked   map[string]uint64
	blocked map[string]uint64
	clients map[string]uint64
	hours   [Hours]hourSlot
	pruned  uint64 // entries dropped by pruning (the tops are then estimates)
}

// NewQueryStats makes the tables with a fresh client-hash key.
func NewQueryStats() *QueryStats {
	q := &QueryStats{asked: map[string]uint64{}, blocked: map[string]uint64{}, clients: map[string]uint64{}}
	_, _ = rand.Read(q.key[:]) // crypto/rand.Read never returns an error (Go 1.24+: it aborts)
	return q
}

// Note counts one answered query: its name (lower case; the final dot is dropped), whether it
// was blocked, the source (the zero Addr: not counted per client) and the wall time.
func (q *QueryStats) Note(name string, blocked bool, from netip.Addr, now time.Time) {
	if q == nil {
		return
	}
	name = strings.TrimSuffix(name, ".")
	h := q.clientHash(from)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.bump(q.asked, name, TopCap)
	if blocked {
		q.bump(q.blocked, name, TopCap)
	}
	if h != "" {
		q.bump(q.clients, h, ClientCap)
	}
	hr := now.Unix() / 3600
	s := &q.hours[hr%Hours]
	if s.hour != hr {
		*s = hourSlot{hour: hr}
	}
	s.queries++
	if blocked {
		s.blocked++
	}
}

// ClientCode is the anonymous code of a client, the same one the top-clients table keys on;
// "" for no address or no tables.
func (q *QueryStats) ClientCode(a netip.Addr) string {
	if q == nil {
		return ""
	}
	return q.clientHash(a)
}

func (q *QueryStats) clientHash(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	m := hmac.New(sha256.New, q.key[:])
	b, _ := a.Unmap().MarshalBinary()
	m.Write(b)
	return hex.EncodeToString(m.Sum(nil)[:hashBytes])
}

// bump adds one to k; a full table first keeps only its busier half.
func (q *QueryStats) bump(m map[string]uint64, k string, most int) {
	if _, ok := m[k]; !ok && len(m) >= most {
		q.prune(m, most/2)
	}
	m[k]++
}

func (q *QueryStats) prune(m map[string]uint64, keep int) {
	all := ranked(m)
	for _, e := range all[keep:] {
		delete(m, e.Key)
		q.pruned++
	}
}

// Entry is one row of a top table.
type Entry struct {
	Key   string `json:"key"`
	Count uint64 `json:"count"`
}

func ranked(m map[string]uint64) []Entry {
	out := make([]Entry, 0, len(m))
	for k, v := range m {
		out = append(out, Entry{k, v})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if c := cmp.Compare(b.Count, a.Count); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

func top(m map[string]uint64) []Entry {
	r := ranked(m)
	return r[:min(len(r), TopShown)]
}

// Hour is one hour of the last day; Share is null without queries (never 0).
type Hour struct {
	Start   int64    `json:"start_ts"`
	Queries uint64   `json:"queries"`
	Blocked uint64   `json:"blocked"`
	Share   *float64 `json:"blocked_share"`
}

// Report is the statistics for the owner's page.
type Report struct {
	TopAsked   []Entry `json:"top_asked"`
	TopBlocked []Entry `json:"top_blocked"`
	TopClients []Entry `json:"top_clients"` // keys are HMAC hashes, never addresses
	Hours      []Hour  `json:"hours"`       // oldest first, the last 24 hours; an hour with no query is absent
	Estimated  bool    `json:"estimated"`   // a table was pruned: the counts are lower bounds
}

// Report copies the tables at now.
func (q *QueryStats) Report(now time.Time) Report {
	q.mu.Lock()
	defer q.mu.Unlock()
	r := Report{TopAsked: top(q.asked), TopBlocked: top(q.blocked), TopClients: top(q.clients), Hours: []Hour{}, Estimated: q.pruned > 0}
	cur := now.Unix() / 3600
	for hr := cur - Hours + 1; hr <= cur; hr++ {
		s := q.hours[((hr%Hours)+Hours)%Hours]
		if s.hour != hr || s.queries == 0 {
			continue
		}
		v := float64(s.blocked) / float64(s.queries)
		r.Hours = append(r.Hours, Hour{Start: hr * 3600, Queries: s.queries, Blocked: s.blocked, Share: &v})
	}
	return r
}

// Reset empties the name and client tables (a new day); the hours roll by themselves.
func (q *QueryStats) Reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	clear(q.asked)
	clear(q.blocked)
	clear(q.clients)
	q.pruned = 0
}
