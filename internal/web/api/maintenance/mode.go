//go:build !router

package maintenance

import (
	"errors"
	"net/http"

	"nmb/internal/obs/auditlog"
	"nmb/internal/web/server"
)

// RouteMode switches maintenance mode (package AUDIT-2; F-04c 3.8.3, F-04e maint.set): on only
// after the off-device target confirmed a check record, else 409 maint_no_remote_target or
// maint_remote_unreachable.
const RouteMode = "system.maint.mode"

// Mode is maintenance mode as the area uses it.
type Mode interface {
	Start(r *server.Request) error
	Stop() error
	On() bool
}

func (a *Area) modeRoute() server.Route {
	return server.Route{ID: RouteMode, Method: http.MethodPost, Pattern: base + "/mode", Role: server.RoleOwner,
		Rate: server.RateAction, MaxBody: 128, Handler: a.serveMode,
		Body: []server.Field{{Name: "on", Kind: server.KindBool, Required: true},
			{Name: "confirm", Kind: server.KindEnum, Enum: []string{"YES"}, Required: true}}}
}

func (a *Area) serveMode(r *server.Request) server.Answer {
	var err error
	if r.Body.Bool("on") {
		err = a.d.Mode.Start(r)
	} else {
		err = a.d.Mode.Stop()
	}
	var ref *auditlog.Refused
	switch {
	case errors.As(err, &ref):
		return server.Answer{Err: &server.Error{Code: ref.Code, Detail: "maintenance mode needs a confirmed off-device audit target"}}
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the audit record cannot be written"}}
	}
	return server.Answer{Body: map[string]any{"mode": map[string]any{"on": a.d.Mode.On()}}}
}
