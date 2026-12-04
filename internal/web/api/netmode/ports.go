//go:build !router

package netmode

import (
	"net/http"

	"nmb/internal/web/server"
)

// The wired ports and the cable's priority (package NETGAPS item 2; Python's
// /api/network/lan-topology and /api/network/enforce-wired-priority): netmode.ports lists the
// wired ports with their carrier and speed; netmode.wired asks nmb-netd to give each cabled port
// its own default route with the wired metric, so speed tests and every unbound socket prefer the
// cable over Wi-Fi. The link speed tests use is netmode.get's measuring link.

// Route ids and addresses.
const (
	RoutePorts = "netmode.ports"
	RouteWired = "netmode.wired"
	portsPath  = "/api/network/lan-topology"
	wiredPath  = "/api/network/enforce-wired-priority"
	wiredAudit = "web_network_wired_priority"
)

func (a *Area) portRoutes() []server.Route {
	return []server.Route{
		{ID: RoutePorts, Method: http.MethodGet, Pattern: portsPath, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.servePorts},
		{ID: RouteWired, Method: http.MethodPost, Pattern: wiredPath, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveWired},
	}
}

func (a *Area) servePorts(r *server.Request) server.Answer {
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "ports"})
	if err != nil || rep.Code != "" {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: map[string]any{"ports": rep.Ports}}
}

func (a *Area) serveWired(r *server.Request) server.Answer {
	return a.withPassword(r, func() server.Answer {
		rep, err := a.d.Net(r.Ctx, NetRequest{Op: "wired"})
		switch {
		case err != nil:
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		case !rep.Applied:
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the network daemon refused",
				Issues: []server.Issue{{Field: "wired", Code: codeWord(rep.Code)}}}}
		}
		if a.d.Audit != nil {
			a.d.Audit(wiredAudit, append([]string{RouteWired}, rep.Wired...))
		}
		return server.Answer{Body: map[string]any{"wired": rep.Wired}}
	})
}
