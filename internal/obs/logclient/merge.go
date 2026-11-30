// Package logclient is the merge client of the component rings (brief C-03 3.4, 3.6; F-04c 3.6.4,
// 3.6.6): it reads log.tail from every component's socket, keeps a cursor per process together
// with the instance stamp of that process (O-F04-319), merges the records by time, then boot, pid
// and seq, and converts them into the compatibility view with the API's id map. S-08 serves its
// answers; nmb-cli reaches them through S-08's routes; after B21 the USB copier uses it too.
package logclient

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	obslog "nmb/internal/obs/log"
	"nmb/internal/status"
)

// Source is one component's log as the client reads it.
type Source interface {
	// Name is the component code.
	Name() string
	// Tail asks log.tail with the filter and cursor.
	Tail(ctx context.Context, a Args) (obslog.Page, error)
	// Instance reads the component's status record and returns its instance stamp.
	Instance(ctx context.Context) (status.Instance, error)
}

// Args are the members of a log.tail request.
type Args struct {
	Level *string        `json:"level,omitempty"`
	Comp  *string        `json:"comp,omitempty"`
	Sub   *string        `json:"sub,omitempty"`
	Q     *string        `json:"q,omitempty"`
	Limit *int           `json:"limit,omitempty"`
	After *obslog.Cursor `json:"after,omitempty"`
}

// Record is one merged record: the line as the component wrote it and its order key.
type Record struct {
	Source string
	Raw    json.RawMessage
	Time   string
	Boot   string
	PID    int
	Seq    int64
}

// Batch is what one read of every source gave.
type Batch struct {
	Records []Record
	// Lost counts per source the records that fell out of its ring before they were read.
	Lost map[string]int64
	// NewInstance names the sources whose process restarted since the last read: their unread
	// records of the old instance are lost, the new instance is read from its oldest record.
	NewInstance []string
}

// Lossy reports whether anything was lost in this batch.
func (b Batch) Lossy() bool { return len(b.NewInstance) > 0 || len(b.Lost) > 0 }

// state is what the client keeps of one source.
type state struct {
	inst   status.Instance
	known  bool
	cursor *obslog.Cursor
}

// Client merges the rings of several components.
type Client struct {
	sources []Source
	states  map[string]*state
}

// New returns a client of the sources.
func New(sources ...Source) *Client {
	c := &Client{sources: sources, states: make(map[string]*state)}
	for _, s := range sources {
		c.states[s.Name()] = &state{}
	}
	return c
}

// ErrSource wraps the failure of one source; the other sources' records are still returned.
var ErrSource = errors.New("logclient: a source did not answer")

// Next reads every source once from its cursor (all pages up to the limit) and returns the
// records merged by time, then boot, pid and seq; each source's own order is kept.
func (c *Client) Next(ctx context.Context, filter Args) (Batch, error) {
	b := Batch{Lost: map[string]int64{}}
	var lists [][]Record
	var failed error
	for _, s := range c.sources {
		recs, err := c.read(ctx, s, filter, &b)
		if err != nil {
			failed = errors.Join(failed, ErrSource)
			continue
		}
		lists = append(lists, recs)
	}
	b.Records = mergeLists(lists)
	if len(b.Lost) == 0 {
		b.Lost = nil
	}
	return b, failed
}

// read reads one source: the instance first (a changed last_restart means a new process, read
// from its oldest record with lost, never with the old cursor), then pages until no more.
func (c *Client) read(ctx context.Context, s Source, filter Args, b *Batch) ([]Record, error) {
	st := c.states[s.Name()]
	inst, err := s.Instance(ctx)
	if err != nil {
		return nil, err
	}
	if st.known && inst != st.inst {
		b.NewInstance = append(b.NewInstance, s.Name())
		st.cursor = nil
		if err := c.oldest(ctx, s, st); err != nil {
			return nil, err
		}
	}
	st.inst, st.known = inst, true
	return c.pages(ctx, s, filter, st, b)
}

// pages reads pages from the cursor until the source has no more. The pages come from another
// process and are untrusted input: a page that says more but holds no record or does not move
// the cursor ends the read, and one read takes at most a ring's worth (RingLines records or
// RingBytes); the rest is read by the next call from the cursor kept, so nothing is lost.
func (c *Client) pages(ctx context.Context, s Source, filter Args, st *state, b *Batch) ([]Record, error) {
	var out []Record
	seen, size := 0, 0
	for {
		a := filter
		a.After = st.cursor
		p, err := s.Tail(ctx, a)
		if err != nil {
			return out, err
		}
		if p.Lost > 0 && st.cursor != nil {
			b.Lost[s.Name()] = addSat(b.Lost[s.Name()], p.Lost)
		}
		out = append(out, records(s.Name(), p)...)
		seen += len(p.Records)
		for _, r := range p.Records {
			size += len(r)
		}
		prev, cur := st.cursor, p.Cursor
		st.cursor = &cur
		if !p.More || len(p.Records) == 0 || !advanced(prev, cur) || seen >= obslog.RingLines || size >= obslog.RingBytes {
			return out, nil
		}
	}
}

// advanced reports whether a page moved the cursor: the first page, another process, or a higher
// seq of the same process.
func advanced(prev *obslog.Cursor, cur obslog.Cursor) bool {
	return prev == nil || prev.Boot != cur.Boot || prev.PID != cur.PID || cur.Seq > prev.Seq
}

// addSat adds a source's lost count without overflow.
func addSat(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// oldest sets the cursor before the oldest record of a new instance: one call learns its boot and
// pid, the cursor then names seq 0 of that process.
func (c *Client) oldest(ctx context.Context, s Source, st *state) error {
	one := 1
	p, err := s.Tail(ctx, Args{Limit: &one})
	if err != nil {
		return err
	}
	st.cursor = &obslog.Cursor{Boot: p.Cursor.Boot, PID: p.Cursor.PID, Seq: 0}
	return nil
}

func records(src string, p obslog.Page) []Record {
	out := make([]Record, 0, len(p.Records))
	for _, raw := range p.Records {
		var k struct {
			Time string `json:"time"`
			Boot string `json:"boot"`
			PID  int    `json:"pid"`
			Seq  int64  `json:"seq"`
		}
		if json.Unmarshal(raw, &k) != nil {
			continue
		}
		out = append(out, Record{Source: src, Raw: raw, Time: k.Time, Boot: k.Boot, PID: k.PID, Seq: k.Seq})
	}
	return out
}

// less is the merge order: time (RFC 3339 UTC of one width sorts as text), then boot, pid, seq.
func less(a, b Record) bool {
	if a.Time != b.Time {
		return a.Time < b.Time
	}
	if a.Boot != b.Boot {
		return a.Boot < b.Boot
	}
	if a.PID != b.PID {
		return a.PID < b.PID
	}
	return a.Seq < b.Seq
}

// mergeLists is a k-way merge: it always takes the smallest head, so each list keeps its own
// order even where its times step back.
func mergeLists(lists [][]Record) []Record {
	n := 0
	for _, l := range lists {
		n += len(l)
	}
	out := make([]Record, 0, n)
	heads := make([]int, len(lists))
	for len(out) < n {
		best := -1
		for i, l := range lists {
			if heads[i] < len(l) && (best < 0 || less(l[heads[i]], lists[best][heads[best]])) {
				best = i
			}
		}
		out = append(out, lists[best][heads[best]])
		heads[best]++
	}
	return out
}
