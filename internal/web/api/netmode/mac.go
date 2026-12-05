//go:build !router

package netmode

import (
	"net"
	"net/http"

	"nmb/internal/web/server"
)

// The WAN MAC address (package NETGAPS item 1; Python's /api/network/mac): netmode.mac shows
// the WAN link, its address now, its factory address and network.wan_mac; netmode.mac_set sets
// network.wan_mac to a locally administered or cloned unicast address, or "" for the factory
// one, as a timed settings change (the password again; kept only when confirmed in 300 s).

// Route ids and address.
const (
	RouteMAC    = "netmode.mac"
	RouteMACSet = "netmode.mac_set"
	macPath     = "/api/network/mac"
	memberMAC   = "mac"
	macTextLen  = 17
)

func (a *Area) macRoutes() []server.Route {
	return []server.Route{
		{ID: RouteMAC, Method: http.MethodGet, Pattern: macPath, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveMAC},
		{ID: RouteMACSet, Method: http.MethodPost, Pattern: macPath, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: memberMAC, Kind: server.KindStr, Required: true, Max: macTextLen, Check: unicastMAC},
				{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveMACSet},
	}
}

// unicastMAC: "" (the factory address) or aa:bb:cc:dd:ee:ff that is neither a group address nor
// all zeros; nmb-netd checks it again.
func unicastMAC(s string) bool {
	if s == "" {
		return true
	}
	hw, err := net.ParseMAC(s)
	return err == nil && len(s) == macTextLen && len(hw) == 6 && hw[0]&1 == 0 && [6]byte(hw) != [6]byte{}
}

func (a *Area) serveMAC(r *server.Request) server.Answer {
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "mac"})
	switch {
	case err != nil || rep.Code == "unsupported":
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	case rep.Code != "":
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "no WAN link is known", Params: map[string]any{"reason": codeWord(rep.Code)}}}
	}
	return server.Answer{Body: map[string]any{"mac": rep.MAC}}
}

func (a *Area) serveMACSet(r *server.Request) server.Answer {
	return a.applyValues(r, map[string]string{"wan_mac": r.Body.Str(memberMAC)}, RouteMACSet)
}
