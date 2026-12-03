//go:build !router

package events

import (
	"context"
	"errors"
	"sort"
	"sync/atomic"

	"nmb/internal/export"
	"nmb/internal/probe/outage"
)

// The file-store source (brief 4.3 "Now"): routerd's outage list in memory (the newest
// MaxOutageRows closed rows of this run of the daemon, plus the open one). Each row gives
// outage_start (crit, probe, params {outage, cause[, clock]}, ts = start) and, when closed,
// outage_end (info, probe, params {outage, duration_ms, duration_src}, ts = end). Event ids
// are 2 x row id (start) and 2 x row id + 1 (end): stable while the row exists; they are
// file-store ids that C-02's real ids replace (B3, cursor v2). Ordered by event id.

// OutagePage is one page of routerd's outage list (routerd.OutagePage without its store code):
// closed rows oldest first, whether more follow, and on the last page the open outage carrying
// the id it keeps when it closes.
type OutagePage struct {
	Rows []outage.Row
	More bool
	Open *outage.Row
}

// OutageReader reads the rows with an id above after, limit at most (routerd.OutageReader).
type OutageReader func(after int64, limit int) OutagePage

// Read bounds: the reader's page size (routerd.MaxOutageRows) and the pages one call may read.
const (
	outagePageRows = 64
	maxOutagePages = 64
)

// Kinds, severities and the source of the outage events (F-04c 3.4.5).
const (
	kindStart = "outage_start"
	kindEnd   = "outage_end"
	sevStart  = "crit"
	sevEnd    = "info"
	srcProbe  = "probe"
	maxRowID  = (maxSafe - 1) / 2 // 2 x id + 1 stays a safe integer
)

// errPaging is returned when the reader breaks its contract (ids that do not grow, too many pages).
var errPaging = errors.New("web/api/events: the outage reader broke the paging contract")

// FileSource is the Source over routerd's outage list. Until Attach the list is empty (no
// outage engine runs, or it has not started yet).
type FileSource struct {
	read atomic.Pointer[OutageReader]
}

// NewFileSource makes an empty source; Attach gives it routerd's reader.
func NewFileSource() *FileSource { return &FileSource{} }

// Attach sets the reader (routerd.WebDeps.Outages calls it once the engine started).
func (s *FileSource) Attach(r OutageReader) {
	if r != nil {
		s.read.Store(&r)
	}
}

// CursorVersion is v1: the file store orders by event id.
func (*FileSource) CursorVersion() string { return cursorV1 }

// Next answers one page below before (by id), scanning at most limit x ScanFactor events.
func (s *FileSource) Next(ctx context.Context, before export.Key, limit int, f Filter) (Page, error) {
	if limit < 1 {
		return Page{}, errors.New("web/api/events: limit below 1")
	}
	all, err := s.events()
	if err != nil {
		return Page{}, err
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	return scan(all, before, limit, f), nil
}

// events reads the whole list (at most MaxOutageRows rows and the open one) as events, newest
// id first.
func (s *FileSource) events() ([]Event, error) {
	p := s.read.Load()
	if p == nil {
		return nil, nil
	}
	var out []Event
	after := int64(0)
	for range maxOutagePages {
		page := (*p)(after, outagePageRows)
		for i := range page.Rows {
			row := &page.Rows[i]
			if row.ID <= after || row.ID > maxRowID || row.EndTS == 0 {
				return nil, errPaging
			}
			after = row.ID
			out = append(out, startEvent(row), endEvent(row))
		}
		if page.More && len(page.Rows) > 0 {
			continue
		}
		if o := page.Open; o != nil && o.ID > after && o.ID <= maxRowID {
			out = append(out, startEvent(o))
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
		return out, nil
	}
	return nil, errPaging
}

// startEvent is the outage_start of a row.
func startEvent(r *outage.Row) Event {
	params := map[string]any{"outage": r.ID, "cause": r.Cause}
	if r.Clock == outage.ClockUnsynced {
		params["clock"] = outage.ClockUnsynced // F-04c 3.4.1 reserved key
	}
	return Event{ID: 2 * r.ID, TS: r.StartTS, Severity: sevStart, Source: srcProbe, Kind: kindStart, Params: params}
}

// endEvent is the outage_end of a closed row; an unknown duration source is absent.
func endEvent(r *outage.Row) Event {
	params := map[string]any{"outage": r.ID, "duration_ms": r.DurationMs}
	if r.DurationSrc != "" {
		params["duration_src"] = r.DurationSrc
	}
	if r.Clock == outage.ClockUnsynced {
		params["clock"] = outage.ClockUnsynced // the end belongs to an outage timed on an unsynced clock
	}
	if r.ClockStep {
		params["clock_step"] = true // the wall clock stepped while it was open (not yet in kinds.json)
	}
	return Event{ID: 2*r.ID + 1, TS: r.EndTS, Severity: sevEnd, Source: srcProbe, Kind: kindEnd, Params: params}
}

// scan is the page of all (newest id first) below before: matching events until limit, at most
// limit x ScanFactor scanned. Next is the last scanned key when events remain below it, so a
// filter matching nothing in the cap still answers an empty page that moves on.
func scan(all []Event, before export.Key, limit int, f Filter) Page {
	i := 0
	if before.Valid {
		i = sort.Search(len(all), func(k int) bool { return all[k].ID < before.ID })
	}
	var p Page
	p.Events = []Event{}
	budget := limit * ScanFactor
	var last export.Key
	for ; i < len(all) && budget > 0 && len(p.Events) < limit; i++ {
		budget--
		last = all[i].key()
		if f.Match(&all[i]) {
			p.Events = append(p.Events, all[i])
		}
	}
	if i < len(all) {
		p.Next = last
	}
	return p
}
