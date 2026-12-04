//go:build !router

package adblock

import "nmb/internal/web/server"

// serveActive switches an enabled list on or off (G4c); the audit keeps the list and on/off.
func (a *Area) serveActive(r *server.Request) server.Answer {
	on := r.Body.Bool("enabled")
	p := r.Body.Str("preset")
	return a.do(r, Action{Verb: "lists.active", Preset: p, Enabled: &on}, "preset", RouteAct, p+" "+onOff(on))
}
