//go:build !router

// Package landev is the LAN devices area of the general build's web API (package G2): the hosts
// the box sees on its LAN, with full hardware addresses, vendors and lease names, for the owner
// only; a bounded scan of the LAN's own subnets can be started and stopped. nmb-netd does the
// work (netdsvc.CallLAN); this area only routes.
package landev

import (
	"context"
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// Route ids, addresses and the verbs they send.
const (
	RouteList     = "lan.devices"
	RouteScan     = "lan.scan"
	RouteScanStop = "lan.scan_stop"
	base          = "/api/network/devices"
	maxBody       = 64
)

// Call runs one lan.* verb in nmb-netd.
type Call func(ctx context.Context, op string) (any, error)

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the LAN devices area.
type Area struct{ call Call }

// New makes the area over netd's verbs.
func New(call Call) (*Area, error) {
	if call == nil {
		return nil, errors.New("landev area: a call is needed")
	}
	return &Area{call: call}, nil
}

// Register adds the routes: all owner only.
func (a *Area) Register(r Registrar) error {
	routes := []server.Route{
		{ID: RouteList, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.verb(RouteList)},
		{ID: RouteScan, Method: http.MethodPost, Pattern: base + "/scan", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxBody, Handler: a.verb(RouteScan)},
		{ID: RouteScanStop, Method: http.MethodPost, Pattern: base + "/scan_stop", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxBody, Handler: a.verb(RouteScanStop)},
	}
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func (a *Area) verb(op string) server.Handler {
	return func(r *server.Request) server.Answer {
		v, err := a.call(r.Ctx, op)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		return server.Answer{Body: v}
	}
}
