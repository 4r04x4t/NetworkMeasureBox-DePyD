//go:build !router

package events

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"nmb/internal/export"
	"nmb/internal/store"
)

// The history database's source (package S-02x, brief S-02 section 12 "C-02 switch"): the
// outages of C-02's store, each giving outage_start and, when closed, outage_end with the ids
// 2 x row id and 2 x row id + 1 (the store's row ids are stable and kept across restarts).
// Ordered by (ts, id), so its cursor is v2; a v1 cursor of the file store is refused (400
// pattern) and the list starts again from the newest.

// OutageRows reads every outage row of the store (the history database's Outages pages).
type OutageRows func(ctx context.Context) ([]store.Outage, error)

// EventRows reads the store's own event rows that the list shows beside the outages (OONI's
// ooni_run, package OPENS-1 item 3); nil: none.
type EventRows func(ctx context.Context) ([]store.Event, error)

// StoreSource is the Source over the store's outages and its listed event rows.
type StoreSource struct {
	rows  OutageRows
	extra EventRows
}

// WithEvents adds the store's event rows that rows reads. Their ids are maxSafe - row id, far
// above any outage's 2 x row id + 1, so the (ts, id) order stays strict.
func (s *StoreSource) WithEvents(rows EventRows) *StoreSource {
	s.extra = rows
	return s
}

// NewStoreSource makes the source; rows must not be nil.
func NewStoreSource(rows OutageRows) (*StoreSource, error) {
	if rows == nil {
		return nil, errors.New("web/api/events: missing outage reader")
	}
	return &StoreSource{rows: rows}, nil
}

// CursorVersion is v2: (ts, id) order.
func (*StoreSource) CursorVersion() string { return cursorV2 }

// Next answers one page below before in (ts, id) order, newest first.
func (s *StoreSource) Next(ctx context.Context, before export.Key, limit int, f Filter) (Page, error) {
	if limit < 1 {
		return Page{}, errors.New("web/api/events: limit below 1")
	}
	rows, err := s.rows(ctx)
	if err != nil {
		return Page{}, err
	}
	all := make([]Event, 0, 2*len(rows))
	for i := range rows {
		o := &rows[i]
		if o.ID < 1 || o.ID > maxRowID {
			continue
		}
		all = append(all, storeStart(o))
		if end, ok := o.End.Get(); ok {
			all = append(all, storeEnd(o, store.MS(end)))
		}
	}
	if s.extra != nil {
		ev, err := s.extra(ctx)
		if err != nil {
			return Page{}, err
		}
		all = appendStored(all, ev)
	}
	sort.Slice(all, func(i, j int) bool { return keyLess(all[j].key(), all[i].key()) })
	return scanKeyed(all, before, limit, f), nil
}

// appendStored adds the store's event rows; a row whose params are not a JSON object has none.
func appendStored(all []Event, rows []store.Event) []Event {
	for i := range rows {
		e := &rows[i]
		if e.ID < 1 || e.ID > maxRowID {
			continue
		}
		params := map[string]any{}
		if json.Unmarshal(e.Params, &params) != nil {
			params = map[string]any{}
		}
		all = append(all, Event{ID: maxSafe - e.ID, TS: store.MS(e.TS), Severity: e.Severity, Source: e.Source, Kind: e.Kind, Params: params})
	}
	return all
}

func keyLess(a, b export.Key) bool { return a.TS < b.TS || a.TS == b.TS && a.ID < b.ID }

func storeStart(o *store.Outage) Event {
	params := map[string]any{"outage": o.ID}
	if c, ok := o.CauseCode.Get(); ok {
		params["cause"] = c
	}
	return Event{ID: 2 * o.ID, TS: store.MS(o.Start), Severity: sevStart, Source: srcProbe, Kind: kindStart, Params: params}
}

func storeEnd(o *store.Outage, end int64) Event {
	params := map[string]any{"outage": o.ID}
	if d, ok := o.DurationMS.Get(); ok {
		params["duration_ms"] = d
	}
	if src, ok := o.DurationSource.Get(); ok {
		params["duration_src"] = src
	}
	return Event{ID: 2*o.ID + 1, TS: end, Severity: sevEnd, Source: srcProbe, Kind: kindEnd, Params: params}
}

// scanKeyed is scan in (ts, id) order: the events strictly below before.
func scanKeyed(all []Event, before export.Key, limit int, f Filter) Page {
	i := 0
	if before.Valid {
		i = sort.Search(len(all), func(k int) bool { return keyLess(all[k].key(), before) })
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
