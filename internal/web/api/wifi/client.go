//go:build !router

package wifi

import (
	"context"
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// The Wi-Fi client routes (package WIFI-CLIENT): join a scanned, hidden or saved network,
// confirm the join, the saved networks and the radios' capabilities. A join or an activate may
// cut the link the owner uses, so it takes the current password, and nmb-netd goes back to the
// previous network after 300 s unless wifi.confirm comes. The passphrase goes to nmb-netd once
// and is never answered, logged or put in an audit line (the audit names the route only).
const (
	RouteJoin     = "wifi.join"
	RouteConfirm  = "wifi.confirm"
	RouteSaved    = "wifi.saved"
	RouteActivate = "wifi.saved.activate"
	RouteDelete   = "wifi.saved.delete"
	RouteCaps     = "wifi.capabilities"
	memberSSID    = "ssid"
	memberPass    = "passphrase"
	memberHidden  = "hidden"
	memberOpen    = "open"
	memberSave    = "save"
	maxSSID       = 32
	maxPass       = 64
	auditEvent    = "web_wifi_client"
)

// ClientRequest is one client verb for nmb-netd (netdsvc.WifiRequest).
type ClientRequest struct {
	Op     string
	SSID   string
	Pass   string
	Hidden bool
	Open   bool
	Save   bool
}

// Client is what the client routes need.
type Client struct {
	Call  func(ctx context.Context, r ClientRequest) (any, error)
	Caps  func(ctx context.Context) (any, error)
	Audit func(event string, names []string)
}

// WithClient adds the client routes to the area.
func (a *Area) WithClient(c Client) error {
	if c.Call == nil || c.Caps == nil || c.Audit == nil {
		return errors.New("wifi area: the client needs a call, a capabilities read and an audit")
	}
	a.client = &c
	return nil
}

func (a *Area) clientRoutes() []server.Route {
	if a.client == nil {
		return nil
	}
	pw := server.Field{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}
	ssid := server.Field{Name: memberSSID, Kind: server.KindStr, Required: true, Min: 1, Max: maxSSID}
	post := func(id, path string, body []server.Field, h server.Handler) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: base + path, Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxBody, Body: body, Handler: h}
	}
	get := func(id, path string, h server.Handler) server.Route {
		return server.Route{ID: id, Method: http.MethodGet, Pattern: base + path, Role: server.RoleOwner, Rate: server.RateRead, Handler: h}
	}
	join := []server.Field{ssid, pw, {Name: memberPass, Kind: server.KindStr, Max: maxPass},
		{Name: memberHidden, Kind: server.KindBool}, {Name: memberOpen, Kind: server.KindBool}, {Name: memberSave, Kind: server.KindBool}}
	return []server.Route{
		post(RouteJoin, "/join", join, a.clientVerb(RouteJoin, true)),
		post(RouteConfirm, "/confirm", nil, a.clientVerb(RouteConfirm, false)),
		post(RouteActivate, "/saved/activate", []server.Field{ssid, pw}, a.clientVerb(RouteActivate, true)),
		post(RouteDelete, "/saved/delete", []server.Field{ssid}, a.clientVerb(RouteDelete, false)),
		get(RouteSaved, "/saved", a.clientVerb(RouteSaved, false)),
		get(RouteCaps, "/capabilities", a.serveCaps),
	}
}

// clientVerb is one client route; password: the owner's current password is checked first.
func (a *Area) clientVerb(op string, password bool) server.Handler {
	return func(r *server.Request) server.Answer {
		if password {
			pw := []byte(r.Body.Str(memberPassword))
			refusal := loginRefusal(r.Confirm(pw))
			clear(pw)
			if refusal != nil {
				return server.Answer{Err: refusal}
			}
		}
		req := ClientRequest{Op: op, SSID: r.Body.Str(memberSSID), Pass: r.Body.Str(memberPass),
			Hidden: r.Body.Bool(memberHidden), Open: r.Body.Bool(memberOpen), Save: r.Body.Bool(memberSave)}
		if op != RouteSaved {
			if !a.mu.TryLock() {
				return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another Wi-Fi change runs", RetryAfterS: 1}}
			}
			defer a.mu.Unlock()
			a.client.Audit(auditEvent, []string{op})
		}
		v, err := a.client.Call(r.Ctx, req)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		return server.Answer{Body: v}
	}
}

func (a *Area) serveCaps(r *server.Request) server.Answer {
	v, err := a.client.Caps(r.Ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: v}
}
