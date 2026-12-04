//go:build !router

package speed

import (
	"errors"
	"net/http"

	"nmb/internal/speed/runner"
	"nmb/internal/web/server"
)

// The refusal pause card (package HEAL slice 2; Python /api/speed/anti-ban and
// /api/speed/anti-ban/clear): the engines of the set in a refusal pause, why and the time left,
// and an end of one pause or of all. Owner only; the clear is a CSRF-checked POST, audited.
const (
	RouteAntiBan      = "speed.antiban"
	RouteAntiBanClear = "speed.antiban.clear"
	pathAntiBan       = "/api/speed/anti-ban"
	pathAntiBanClear  = "/api/speed/anti-ban/clear"
	auditAntiBanClear = "web_speed_pause_clear"
	maxEngineName     = 32
)

// AntiBanView is the card's record.
type AntiBanView struct {
	Paused []runner.EnginePause `json:"paused"`
	Now    int64                `json:"now_ms"`
}

// ClearAnswer is the clear's answer: the engines whose pause ended, and the card after it.
type ClearAnswer struct {
	Cleared []string    `json:"cleared"`
	View    AntiBanView `json:"view"`
}

func (a *Area) antiBanRoutes() []server.Route {
	clear := []server.Field{{Name: "engine", Kind: server.KindStr, Min: 1, Max: maxEngineName, Required: true, Check: engineWord}}
	return []server.Route{
		{ID: RouteAntiBan, Method: http.MethodGet, Pattern: pathAntiBan, Role: server.RoleOwner, Rate: server.RateRead,
			Handler: a.serveAntiBan},
		{ID: RouteAntiBanClear, Method: http.MethodPost, Pattern: pathAntiBanClear, Role: server.RoleOwner,
			Rate: server.RateAction, MaxBody: 128, Body: clear, Handler: a.serveAntiBanClear},
	}
}

// engineWord is the grammar of an engine code: a-z, 0-9 and _.
func engineWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func (a *Area) antiBanView() AntiBanView {
	p := a.d.Runner.Paused()
	if p == nil {
		p = []runner.EnginePause{}
	}
	return AntiBanView{Paused: p, Now: a.d.Clock.Wall().UnixMilli()}
}

func (a *Area) serveAntiBan(*server.Request) server.Answer {
	return server.Answer{Body: a.antiBanView()}
}

// serveAntiBanClear ends the pause of the engine named ("all": every engine of the set). An
// engine not of the build's set is refused and nothing is cleared or audited.
func (a *Area) serveAntiBanClear(r *server.Request) server.Answer {
	engine := r.Body.Str("engine")
	cleared, err := a.d.Runner.ClearPause(engine)
	if errors.Is(err, runner.ErrNotInSet) {
		return refuse(server.CodeNotAllowed, "engine", "not an engine of this build", nil)
	}
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the pause was not cleared"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditAntiBanClear, cleared)
	}
	return server.Answer{Body: ClearAnswer{Cleared: cleared, View: a.antiBanView()}}
}
