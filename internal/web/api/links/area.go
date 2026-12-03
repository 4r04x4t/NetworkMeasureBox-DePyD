//go:build !router

// Package links is the read-only network links area of the general build's web API (package
// N-01b, brief docs/briefs/N-01.md 3.1-3.5; orchestrator decision 2026-12-03): links.list, the
// links with their state, addresses and default routes, for the owner only (addresses are
// personal, as in the speed rows). MAC addresses are never shown. Handlers only format: the view
// comes from the daemon's link watcher.
package links

import (
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// Route id and address.
const (
	RouteList = "links.list"
	base      = "/api/links"
)

// States of the view.
const (
	StateOK      = "ok"
	StateUnknown = "unknown" // the watcher has no snapshot (not started, or it failed: Reason)
)

// DefaultRoute is one default route through a link.
type DefaultRoute struct {
	Family  int     `json:"family"` // 4 or 6
	Gateway *string `json:"gateway"`
	Metric  uint32  `json:"metric"`
	Owned   bool    `json:"nmb"`
	Dead    bool    `json:"linkdown"` // the kernel flags the route linkdown or dead
}

// Link is one link of the view. Carrier is absent when the kernel did not say.
type Link struct {
	Name          string         `json:"name"`
	Index         int32          `json:"index"`
	Kind          string         `json:"kind"`
	AdminUp       bool           `json:"admin_up"`
	Carrier       *bool          `json:"carrier"`
	OperState     string         `json:"operstate"`
	UsableV4      bool           `json:"usable_ipv4"`
	UsableV6      bool           `json:"usable_ipv6"`
	Addresses     []string       `json:"addresses"`
	DefaultRoutes []DefaultRoute `json:"default_routes"`
}

// View is the answer of links.list.
type View struct {
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Links   []Link `json:"links"`
	Resyncs uint64 `json:"resyncs"`
	Events  uint64 `json:"events"`
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the links area.
type Area struct{ view func() View }

// New makes the area over the view source.
func New(view func() View) (*Area, error) {
	if view == nil {
		return nil, errors.New("links area: a view source is needed")
	}
	return &Area{view: view}, nil
}

// Register adds the area's route.
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{ID: RouteList, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner,
		Rate: server.RateRead, Handler: a.serveList})
}

func (a *Area) serveList(*server.Request) server.Answer { return server.Answer{Body: a.view()} }
