//go:build !router

package config

import (
	"maps"
	"net/http"
	"slices"
	"time"

	"nmb/internal/web/server"
)

// Route ids and the address (F-04e 4.17 rows config.get, config.set).
const (
	RouteGet  = "config.get"
	RouteSet  = "config.set"
	RouteKeys = "config.keys"
	path      = "/api/config"
	keysPath  = "/api/config/keys"
)

// Limits (F-04e 4.2, 4.17; RT-WEB-2 webactions.go D8, kept global for the box).
const (
	maxSetBody      = 256 << 10 // config.set body
	maxValueBytes   = 512       // a setting's text (a host is at most 253 bytes)
	maxPassword     = 128       // as auth.login's password
	maxNameBytes    = 64
	maxClear        = 32 // F-04e 4.9 list(key, 32)
	settingsGap     = 10 * time.Second
	settingsWindow  = time.Hour
	settingsPerHour = 12
	memberRecheck   = "current_password"
	memberClear     = "clear"
	keepMark        = "__KEEP_CURRENT__" // F-04a 3.6
)

// routes is the area's table (REQ-RM-1248).
func (a *Area) routes() []server.Route {
	return []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: path, Role: server.RoleOwner, Rate: server.RateRead,
			Handler: a.serveGet},
		{ID: RouteSet, Method: http.MethodPost, Pattern: path, Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxSetBody, Body: a.setFields(), Handler: a.serveSet},
		{ID: RouteKeys, Method: http.MethodGet, Pattern: keysPath, Role: server.RoleOwner, Rate: server.RateRead,
			Handler: a.serveKeys},
	}
}

// setFields declares every member config.set takes: the web keys and their aliases (a value in
// either JSON form, checked by the WebTable), the API names of the keys the web may not write (so
// that they answer 403, not unknown_field), clear and current_password. Every other name is
// unknown_field by S-01g's strict reader.
func (a *Area) setFields() []server.Field {
	var out []server.Field
	text := func(name string) server.Field {
		return server.Field{Name: name, Kind: server.KindText, Min: 0, Max: maxValueBytes}
	}
	for _, e := range a.names.web {
		f := text(e.api)
		f.Alias = e.alias
		out = append(out, f)
	}
	for _, g := range a.groups {
		for _, e := range g.keys {
			out = append(out, text(e.api))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.names.forbidden)) {
		out = append(out, text(name))
	}
	return append(out,
		server.Field{Name: memberClear, Kind: server.KindStrList, Min: 1, Max: maxNameBytes, MaxItems: maxClear},
		server.Field{Name: memberRecheck, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword})
}

// window is one limit on the monotonic clock: at least gap between two counted events and at most
// most of them in span (RT-WEB-2's rate).
type window struct {
	gap, span time.Duration
	most      int
	at        []time.Duration
}

func newWindow(gap, span time.Duration, most int) window {
	return window{gap: gap, span: span, most: most}
}

// wait is how long until an event may be counted (0 or less: now).
func (w *window) wait(now time.Duration) time.Duration {
	for len(w.at) > 0 && now-w.at[0] >= w.span {
		w.at = w.at[1:]
	}
	n := len(w.at)
	if n == 0 {
		return 0
	}
	wait := w.gap - (now - w.at[n-1])
	if n >= w.most {
		wait = max(wait, w.span-(now-w.at[0]))
	}
	return wait
}

func (w *window) add(now time.Duration) { w.at = append(w.at, now) }

func (a *Area) now() time.Duration { return a.d.Clock.Mono().Sub(a.base) }

// retryAfter is a wait as whole seconds, at least one.
func retryAfter(wait time.Duration) int64 {
	return max(int64((wait+time.Second-1)/time.Second), 1)
}
