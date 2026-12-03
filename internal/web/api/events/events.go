//go:build !router

// Package events is the events area of the general build's web API (brief S-02, part S-02c):
// events.list, GET /api/events. It answers F-04c 3.4.1 event records newest first with a keyset
// cursor; the handler only parses and formats, the records come from a Source.
//
// Now (file stores) the one source is the outage list of routerd (FileSource): each outage row
// gives outage_start and, once closed, outage_end. Later (C-02, package S-02x) C-02's Events
// pager replaces it; the route and the answer stay, the cursor version moves to v2.
//
// events.own is not served here (C-07 windows are not on the general build): unregistered, 404.
//
// Wiring (S-02w, the integrator's): fulld makes a FileSource, sets routerd.WebDeps.Outages to
// hand routerd's reader to FileSource.Attach, and calls Register(srv, Deps{Source: src}) before
// Serve.
package events

import (
	"context"
	"errors"

	"nmb/internal/export"
	"nmb/internal/web/server"
)

// Event is one F-04c 3.4.1 record. Detail is the canonical English rendering (F-04c 3.4.6);
// empty (absent in the answer) while C-06's renderer is not linked, never free text.
type Event struct {
	ID       int64          `json:"id"`
	TS       int64          `json:"ts"`
	Severity string         `json:"severity"`
	Source   string         `json:"source"`
	Kind     string         `json:"kind"`
	Params   map[string]any `json:"params"`
	Detail   string         `json:"detail,omitempty"`
}

// key is the event's position in the order of a page.
func (e *Event) key() export.Key { return export.Key{TS: e.TS, ID: e.ID, Valid: true} }

// Filter is what a call asks for; an empty member does not filter. From and To are wall ms,
// both ends included, used only when Has* is set.
type Filter struct {
	From, To       int64
	HasFrom, HasTo bool
	Severity       string
	Source         string
	Kind           string
}

// Match reports whether e passes the filter.
func (f *Filter) Match(e *Event) bool {
	switch {
	case f.HasFrom && e.TS < f.From, f.HasTo && e.TS > f.To:
		return false
	case f.Severity != "" && e.Severity != f.Severity:
		return false
	case f.Source != "" && e.Source != f.Source:
		return false
	}
	return f.Kind == "" || e.Kind == f.Kind
}

// Page is one answer of a Source: at most limit events, newest first, and Next, the key of the
// last event scanned (valid only when more events follow it).
type Page struct {
	Events []Event
	Next   export.Key
}

// Source gives the events below a key (before not valid: from the newest), filtered, and scans
// at most limit x ScanFactor events per call (the scan cap). CursorVersion is the cursor
// grammar of its key: "v1" on the file store (id order), "v2" with C-02 ((ts, id) order).
type Source interface {
	CursorVersion() string
	Next(ctx context.Context, before export.Key, limit int, f Filter) (Page, error)
}

// ScanFactor bounds the events a call scans: limit x ScanFactor (brief 4.3).
const ScanFactor = 4

// Registrar is where the area puts its route (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Deps are everything the area uses, all passed in.
type Deps struct {
	Source Source
}

// area is the route's state: only its dependencies.
type area struct {
	d Deps
}

// Register adds events.list.
func Register(r Registrar, d Deps) error {
	if r == nil || d.Source == nil {
		return errors.New("web/api/events: missing dependency")
	}
	switch d.Source.CursorVersion() {
	case cursorV1, cursorV2:
	default:
		return errors.New("web/api/events: the source names an unknown cursor version")
	}
	a := &area{d: d}
	return r.Register(a.route())
}
