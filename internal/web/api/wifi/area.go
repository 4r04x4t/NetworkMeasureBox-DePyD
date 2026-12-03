//go:build !router

// Package wifi is the read-only Wi-Fi area of the general build's web API (brief N-07a):
// wifi.status, the wireless interfaces, a station's signal and bit rates and the networks the
// kernel has seen, for the owner only (the network names around the box are personal). It comes
// from nmb-netd's read-only "wifi" verb; it changes nothing and starts no scan. No hardware
// address is ever shown.
package wifi

import (
	"context"
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// Route id and address.
const (
	RouteStatus = "wifi.status"
	base        = "/api/wifi"
)

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the Wi-Fi area.
type Area struct {
	read func(ctx context.Context) (any, error)
}

// New makes the area over netd's read.
func New(read func(ctx context.Context) (any, error)) (*Area, error) {
	if read == nil {
		return nil, errors.New("wifi area: a read is needed")
	}
	return &Area{read: read}, nil
}

// Register adds the area's route.
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner,
		Rate: server.RateRead, Handler: a.serve})
}

func (a *Area) serve(r *server.Request) server.Answer {
	v, err := a.read(r.Ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: v}
}
