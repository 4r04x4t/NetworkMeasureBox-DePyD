//go:build !router

// Package flood is the web area of flood protection (package SEC-FLOOD): the owner reads the
// protection's state and counters and sets its bounds. nmb-netd checks, keeps and applies them
// (firewall.flood.set); nothing here touches the firewall.
package flood

import (
	"context"
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet  = "flood.get"
	RouteSave = "flood.save"
	base      = "/api/flood"
	auditSave = "web_flood_saved"
)

// Settings are the bounds (spec/config/keys.json firewall.*).
type Settings struct {
	Protect        bool   `json:"flood_protect"`
	HostFilter     bool   `json:"host_filter"`
	SynPerSource   uint32 `json:"syn_per_source"`
	SynTotal       uint32 `json:"syn_total"`
	EchoRate       uint32 `json:"echo_per_second"`
	ConnsPerSource uint32 `json:"forward_conns_per_source"`
}

// State is netd's flood status.
type State struct {
	Router   bool              `json:"router"`
	State    string            `json:"state"`
	Mode     string            `json:"mode"`
	Counters map[string]uint64 `json:"counters"`
	Dropped  uint64            `json:"dropped"`
	PerMin   uint64            `json:"per_minute"`
	Alert    bool              `json:"possible_flood"`
	Alerts   uint64            `json:"alerts"`
}

// Deps are the area's parts. Read gives the settings in use and netd's state.
type Deps struct {
	Read  func(ctx context.Context) (Settings, State, error)
	Send  func(ctx context.Context, s Settings) (applied bool, code string, err error)
	Audit func(event string, names []string) // nil: none
}

// Area is the flood area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Read == nil || d.Send == nil {
		return nil, errors.New("flood area: read and send are needed")
	}
	return &Area{d: d}, nil
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	body := []server.Field{
		{Name: "flood_protect", Kind: server.KindBool, Required: true},
		{Name: "host_filter", Kind: server.KindBool, Required: true},
		{Name: "syn_per_source", Kind: server.KindInt, Required: true, Min: 10, Max: 100000},
		{Name: "syn_total", Kind: server.KindInt, Required: true, Min: 100, Max: 1000000},
		{Name: "echo_per_second", Kind: server.KindInt, Required: true, Min: 1, Max: 10000},
		{Name: "forward_conns_per_source", Kind: server.KindInt, Required: true, Min: 10, Max: 100000},
	}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 1024, Body: body, Handler: a.serveSave},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func (a *Area) answer(ctx context.Context) server.Answer {
	s, st, err := a.d.Read(ctx)
	if err != nil {
		return server.Answer{Body: map[string]any{"netd": false}}
	}
	if st.Counters == nil {
		st.Counters = map[string]uint64{}
	}
	return server.Answer{Body: map[string]any{"netd": true, "settings": s, "status": st}}
}

func (a *Area) serveGet(r *server.Request) server.Answer { return a.answer(r.Ctx) }

func (a *Area) serveSave(r *server.Request) server.Answer {
	b := r.Body
	s := Settings{Protect: b.Bool("flood_protect"), HostFilter: b.Bool("host_filter"),
		SynPerSource: uint32(b.Int("syn_per_source")), SynTotal: uint32(b.Int("syn_total")), // #nosec G115 -- checked ranges
		EchoRate: uint32(b.Int("echo_per_second")), ConnsPerSource: uint32(b.Int("forward_conns_per_source"))} // #nosec G115 -- checked ranges
	applied, code, err := a.d.Send(r.Ctx, s)
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network service did not answer"}}
	case code == "invalid":
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the flood settings are not taken",
			Issues: []server.Issue{{Field: "flood", Code: code}}}}
	case !applied:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network service did not keep the settings"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSave, []string{RouteSave})
	}
	return a.answer(r.Ctx)
}
