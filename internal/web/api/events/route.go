//go:build !router

package events

import (
	"net/http"
	"time"

	"nmb/internal/export"
	"nmb/internal/obs/log"
	"nmb/internal/web/server"
)

// Route id, address and input limits (F-04e 4.17 events.list).
const (
	RouteList    = "events.list"
	pathList     = "/api/events"
	defaultLimit = 100
	maxLimit     = 500
	maxKind      = 64
	maxTimeArg   = 35 // the longest RFC 3339 text with fraction and offset
	dayLayout    = "2006-01-02"
)

// severities are F-04c 3.3's event severities (KF-0123: nothing else is a filter).
func severities() []string { return []string{"debug", "info", "warn", "crit"} }

// components are the component codes of F-04c 3.2 (spec/log/components.json).
func components() []string {
	cs := log.Components()
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.String()
	}
	return out
}

// kindOK is the grammar of an event kind code: [a-z][a-z0-9_]{1,63}; exact, no pattern.
func kindOK(s string) bool {
	if len(s) < 2 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// route is the area's one row.
func (a *area) route() server.Route {
	q := []server.Field{
		{Name: "from", Kind: server.KindStr, Min: 1, Max: maxTimeArg},
		{Name: "to", Kind: server.KindStr, Min: 1, Max: maxTimeArg},
		{Name: "severity", Kind: server.KindEnum, Enum: severities()},
		{Name: "source", Kind: server.KindEnum, Enum: components()},
		{Name: "kind", Kind: server.KindStr, Min: 2, Max: maxKind, Check: kindOK},
		{Name: "limit", Kind: server.KindInt, Min: 1, Max: maxLimit},
		{Name: "cursor", Kind: server.KindStr, Min: 1, Max: maxCursor, Check: cursorChars},
	}
	return server.Route{ID: RouteList, Method: http.MethodGet, Pattern: pathList, Role: server.RoleOwner,
		Rate: server.RateRead, Query: q, Handler: a.serveList}
}

// listBody is the answer of events.list.
type listBody struct {
	Events     []Event `json:"events"`
	NextCursor string  `json:"next_cursor,omitempty"`
}

// serveList parses the query, asks the source and formats the page.
func (a *area) serveList(r *server.Request) server.Answer {
	f, e := filterOf(r.Query)
	if e != nil {
		return server.Answer{Err: e}
	}
	limit := int64(defaultLimit)
	if r.Query.Has("limit") {
		limit = r.Query.Int("limit")
	}
	v := a.d.Source.CursorVersion()
	var before export.Key
	if r.Query.Has("cursor") {
		k, ok := parseCursor(v, r.Query.Str("cursor"))
		if !ok {
			return refuse(server.CodePattern, "cursor", "the cursor is not one this box gave")
		}
		before = k
	}
	page, err := a.d.Source.Next(r.Ctx, before, int(limit), f)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the events cannot be read"}}
	}
	body := listBody{Events: page.Events}
	if body.Events == nil {
		body.Events = []Event{}
	}
	if page.Next.Valid {
		body.NextCursor = encodeCursor(v, page.Next)
	}
	return server.Answer{Body: body}
}

// filterOf reads the filters; from after to is 400 invalid.
func filterOf(q server.Values) (Filter, *server.Error) {
	f := Filter{Severity: q.Str("severity"), Source: q.Str("source"), Kind: q.Str("kind")}
	var ok bool
	if q.Has("from") {
		if f.From, ok = timeArg(q.Str("from")); !ok {
			return f, issue(server.CodeType, "from")
		}
		f.HasFrom = true
	}
	if q.Has("to") {
		if f.To, ok = timeArg(q.Str("to")); !ok {
			return f, issue(server.CodeType, "to")
		}
		f.HasTo = true
	}
	if f.HasFrom && f.HasTo && f.From > f.To {
		return f, &server.Error{Code: server.CodeInvalid, Detail: "from is after to"}
	}
	return f, nil
}

// timeArg reads F-04e's time_arg: YYYY-MM-DD (00:00 UTC), an RFC 3339 time with offset, or
// epoch milliseconds as digits; the result is wall ms in 0..2^53-1.
func timeArg(s string) (int64, bool) {
	if n, ok := number(s, 0); ok {
		return n, true
	}
	var t time.Time
	var err error
	if len(s) == len(dayLayout) {
		t, err = time.Parse(dayLayout, s)
	} else {
		t, err = time.Parse(time.RFC3339Nano, s)
	}
	if err != nil {
		return 0, false
	}
	ms := t.UnixMilli()
	return ms, ms >= 0 && ms <= maxSafe
}

// issue is a 400 invalid with one refused member.
func issue(code, field string) *server.Error {
	return &server.Error{Code: server.CodeInvalid, Detail: "a parameter was refused",
		Issues: []server.Issue{{Field: field, Code: code, Key: "api.error." + code}}}
}

// refuse is a 400 with one code naming its member.
func refuse(code, field, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail, Params: map[string]any{"field": field}}}
}
