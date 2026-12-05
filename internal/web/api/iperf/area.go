//go:build !router

// Package iperf is the box's own iPerf3 server's area of the general build's web API (package
// G3c; Python's /api/iperf/server and /api/iperf/server/toggle): iperf.server.get shows the
// server's state, its port, netd's firewall state and its counts; iperf.server.state switches
// it on or off. Owner only. nmbd holds no right: it formats what nmb-iperf3 says over its
// control socket, and nmb-iperf3 decides.
package iperf

import (
	"context"
	"errors"
	"net/http"

	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteGet   = "iperf.server.get"
	RouteState = "iperf.server.state"
	base       = "/api/iperf/server"
	auditEvent = "web_iperf3_server_state"
	maxBody    = 256
	maxCode    = 40
)

// Call sends one request to nmb-iperf3 (ctlproto.Call on its socket).
type Call func(ctx context.Context, r ctlproto.Request) (ctlproto.Reply, error)

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the iPerf3 server's area.
type Area struct {
	call  Call
	audit func(event string, names []string)
}

// New makes the area; audit may be nil.
func New(call Call, audit func(event string, names []string)) (*Area, error) {
	if call == nil {
		return nil, errors.New("iperf area: a call is needed")
	}
	return &Area{call: call, audit: audit}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.get},
		{ID: RouteState, Method: http.MethodPost, Pattern: base, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body:    []server.Field{{Name: "state", Kind: server.KindEnum, Required: true, Enum: []string{ctlproto.StateOn, ctlproto.StateOff}}},
			Handler: a.state},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the iPerf3 server does not answer"}}
}

func (a *Area) get(r *server.Request) server.Answer {
	rep, err := a.call(r.Ctx, ctlproto.Request{Verb: ctlproto.VerbStatus})
	if err != nil || !rep.OK || rep.Status == nil {
		return unavailable()
	}
	return server.Answer{Body: view(*rep.Status)}
}

func (a *Area) state(r *server.Request) server.Answer { return a.apply(r.Ctx, r.Body.Str("state")) }

// apply switches the server; st is on or off (the route's enum).
func (a *Area) apply(ctx context.Context, st string) server.Answer {
	rep, err := a.call(ctx, ctlproto.Request{Verb: ctlproto.VerbSet, State: st})
	switch {
	case err != nil:
		return unavailable()
	case !rep.OK:
		code := rep.Code
		if !word(code) || code == "" {
			code = "refused"
		}
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the iPerf3 server refused",
			Issues: []server.Issue{{Field: "state", Code: code}}}}
	}
	if a.audit != nil {
		a.audit(auditEvent, []string{RouteState, st})
	}
	if rep.Status == nil {
		return server.Answer{Body: map[string]bool{"applied": true}}
	}
	return server.Answer{Body: view(*rep.Status)}
}

// view keeps the codes to the code grammar; the rest are numbers and flags.
func view(s ctlproto.Status) ctlproto.Status {
	if s.State != ctlproto.StateOn {
		s.State = ctlproto.StateOff
	}
	if !word(s.Firewall) {
		s.Firewall = ""
	}
	if !word(s.LastCode) {
		s.LastCode = ""
	}
	return s
}

// word: lower case, digits, "_", at most 40 bytes ("" passes).
func word(s string) bool {
	if len(s) > maxCode {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
