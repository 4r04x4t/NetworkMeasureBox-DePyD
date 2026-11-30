package logclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	"nmb/internal/status"
)

// pageSource answers log.tail with pages from a list and then the last one again and again; with
// advance the cursor's seq rises with every call over the source's life (seq is never reset).
// It gives up after callMax calls of one read, so a client without a bound fails the test
// instead of hanging it.
type pageSource struct {
	pages   []obslog.Page
	advance bool
	calls   int
	seq     int64
}

const callMax = 100_000

var errEndless = errors.New("the client read without end")

func (p *pageSource) Name() string { return "netd" }

func (p *pageSource) Instance(context.Context) (status.Instance, error) {
	return status.Instance{Boot: "00000001", RestartTS: 1}, nil
}

func (p *pageSource) Tail(context.Context, Args) (obslog.Page, error) {
	p.calls++
	if p.calls > callMax {
		return obslog.Page{}, errEndless
	}
	pg := p.pages[min(p.calls-1, len(p.pages)-1)]
	p.seq++
	if p.advance {
		pg.Cursor.Seq = p.seq
	}
	return pg, nil
}

func lineAt(seq int) json.RawMessage {
	return fmt.Appendf(nil, `{"time":"2026-11-12T10:00:00.000Z","level":"info","comp":"netd","event":"e","msg":"m","boot":"00000001","pid":1,"seq":%d}`, seq)
}

// T-C03-16 (pages read back from another process are untrusted): a source that always says more
// ends the read: at once with a cursor that does not move or a page without records, with a
// moving cursor after a ring's worth (RingLines records, or RingBytes of large ones); a lost count
// stops at the largest int64.
func TestPagingBounded(t *testing.T) {
	cur := obslog.Cursor{Boot: "00000001", PID: 1, Seq: 5}
	one := obslog.Page{Records: []json.RawMessage{lineAt(5)}, Cursor: cur, More: true, Lost: math.MaxInt64}
	big := one
	big.Records = []json.RawMessage{json.RawMessage(`{"msg":"` + strings.Repeat("b", 16000-10) + `"}`)}
	for _, c := range []struct {
		name    string
		src     *pageSource
		maxCall int
	}{
		{"a cursor that does not move", &pageSource{pages: []obslog.Page{one}}, 1},
		{"a page without records", &pageSource{pages: []obslog.Page{{Cursor: cur, More: true, Lost: math.MaxInt64}}, advance: true}, 1},
		{"a moving cursor", &pageSource{pages: []obslog.Page{one}, advance: true}, obslog.RingLines},
		{"large records", &pageSource{pages: []obslog.Page{big}, advance: true}, obslog.RingBytes/16000 + 1},
	} {
		c.src.pages = append([]obslog.Page{{Cursor: cur}}, c.src.pages...) // the first read sets the cursor
		cl := New(c.src)
		if _, err := cl.Next(context.Background(), Args{}); err != nil {
			t.Fatal(err)
		}
		c.src.calls = 0
		c.src.pages = c.src.pages[1:]
		b, err := cl.Next(context.Background(), Args{})
		if err != nil || c.src.calls > c.maxCall || len(b.Records) > obslog.RingLines || b.Lost["netd"] != math.MaxInt64 {
			t.Errorf("%s: %d calls (at most %d), %d records, lost %d: %v", c.name, c.src.calls, c.maxCall, len(b.Records),
				b.Lost["netd"], err)
		}
	}
}

// T-C03-07 (the API's limit is the caller's): a limit below 0 or above the map's size answers
// within the map, never a panic.
func TestSinceLimitBounds(t *testing.T) {
	m := &IDMap{epoch: 7, max: 4}
	for i := range 6 {
		m.Add([]Record{{Raw: lineAt(i)}})
	}
	for _, limit := range []int{-1, math.MinInt, 0, 5, math.MaxInt} {
		for _, has := range []bool{false, true} {
			a := m.Since(2, 7, has, limit, time.UTC)
			if len(a.Records) > max(limit, 0) || len(a.Records) > 4 {
				t.Errorf("limit %d since %v: %d records", limit, has, len(a.Records))
			}
		}
	}
}

// FuzzMergePages: any pages from a source: the read ends, holds at most a ring's worth plus one
// page, and counts no negative loss.
func FuzzMergePages(f *testing.F) {
	f.Add([]byte(`[{"records":[{"time":"t","seq":1}],"cursor":{"boot":"00000001","pid":1,"seq":1},"more":true,"lost":3}]`), true)
	f.Add([]byte(`[{"records":[],"cursor":{},"more":true},{"records":[{}],"more":false}]`), false)
	f.Fuzz(func(t *testing.T, raw []byte, advance bool) {
		var pages []obslog.Page
		if json.Unmarshal(raw, &pages) != nil || len(pages) == 0 {
			return
		}
		most := 0
		for _, p := range pages {
			most = max(most, len(p.Records))
		}
		src := &pageSource{pages: pages, advance: advance}
		cl := New(src)
		for range 2 {
			src.calls = 0
			b, err := cl.Next(context.Background(), Args{})
			if errors.Is(err, ErrSource) && src.calls > callMax || len(b.Records) >= obslog.RingLines+most+1 || b.Lost["netd"] < 0 {
				t.Fatalf("%d calls, %d records, lost %d: %v", src.calls, len(b.Records), b.Lost["netd"], err)
			}
		}
	})
}

// FuzzIDMapSince: any since_id, epoch and limit of the API's caller against a map that dropped
// its oldest ids: no panic, at most limit records, ids rising and above since_id unless lost.
func FuzzIDMapSince(f *testing.F) {
	f.Add(int64(3), int64(7), true, 2, uint8(10))
	f.Add(int64(-1), int64(0), false, -5, uint8(0))
	f.Fuzz(func(t *testing.T, n, epoch int64, has bool, limit int, adds uint8) {
		m := &IDMap{epoch: 7, max: 16}
		for i := range int(adds % 40) {
			m.Add([]Record{{Raw: lineAt(i)}})
		}
		a := m.Since(n, epoch, has, limit, time.UTC)
		if len(a.Records) > max(limit, 0) || len(a.Records) > 16 || a.LastID > m.last {
			t.Fatalf("%d records, last_id %d of %d", len(a.Records), a.LastID, m.last)
		}
		for i, r := range a.Records {
			if i > 0 && r.ID <= a.Records[i-1].ID || has && !a.Lost && r.ID <= n || r.ID > a.LastID {
				t.Fatalf("ids %+v since %d (lost %v, last_id %d)", a.Records, n, a.Lost, a.LastID)
			}
		}
	})
}

// T-C03-07 (F-04c 3.6.6): a since_id older than the oldest id still mapped gives the oldest
// records held with lost, never a silent gap; the id just before the oldest held is no gap.
func TestSinceEvictedIsLost(t *testing.T) {
	m := &IDMap{epoch: 7, max: 3}
	for i := range 6 {
		m.Add([]Record{{Raw: lineAt(i)}}) // ids 1..6; held 4, 5, 6
	}
	for _, c := range []struct {
		since int64
		lost  bool
		first int64
	}{{1, true, 4}, {2, true, 4}, {3, false, 4}, {5, false, 6}} {
		a := m.Since(c.since, 7, true, 10, time.UTC)
		if a.Lost != c.lost || len(a.Records) == 0 || a.Records[0].ID != c.first {
			t.Errorf("since %d: lost %v, %d records %+v", c.since, a.Lost, len(a.Records), a.Records)
		}
	}
}
