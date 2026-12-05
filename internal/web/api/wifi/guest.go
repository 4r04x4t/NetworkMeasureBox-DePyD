//go:build !router

package wifi

import (
	"errors"
	"net/http"

	"nmb/internal/web/server"
)

// The guest receiver routes (package GAPS-6 item 1): the box joins the owner's upstream guest
// Wi-Fi as a client on a second interface while it stays on the wired LAN. The wired link the
// owner uses is never touched, so no route asks for the current password; every change is
// audited by its route name only. The passphrase goes to nmb-netd once and is never answered.
const (
	RouteGuest           = "wifi.guest"
	RouteGuestScan       = "wifi.guest.scan"
	RouteGuestConnect    = "wifi.guest.connect"
	RouteGuestDisconnect = "wifi.guest.disconnect"
	RouteGuestJoin       = "wifi.guest.join"
	RouteGuestSaved      = "wifi.guest.saved"
	RouteGuestActivate   = "wifi.guest.saved.activate"
	RouteGuestDelete     = "wifi.guest.saved.delete"
	RouteGuestProbe      = "wifi.guest.probe"
	RouteGuestOn         = "wifi.guest.on"
	RouteGuestOff        = "wifi.guest.off"
	auditGuest           = "web_wifi_guest"
)

// guestOps maps a route to nmb-netd's verb (netdsvc.OpGuest*).
var guestOps = map[string]string{
	RouteGuest: "guest.status", RouteGuestScan: "guest.scan", RouteGuestConnect: "guest.connect",
	RouteGuestDisconnect: "guest.disconnect", RouteGuestJoin: "guest.join", RouteGuestSaved: "guest.saved",
	RouteGuestActivate: "guest.saved.activate", RouteGuestDelete: "guest.saved.delete", RouteGuestProbe: "guest.probe",
	RouteGuestOn: "guest.on", RouteGuestOff: "guest.off",
}

// WithGuest adds the guest receiver routes; c.Call gets a ClientRequest whose Op is netd's verb.
func (a *Area) WithGuest(c Client) error {
	if c.Call == nil || c.Audit == nil {
		return errors.New("wifi area: the guest receiver needs a call and an audit")
	}
	a.guest = &c
	return nil
}

func (a *Area) guestRoutes() []server.Route {
	if a.guest == nil {
		return nil
	}
	ssid := server.Field{Name: memberSSID, Kind: server.KindStr, Required: true, Min: 1, Max: maxSSID}
	post := func(id, path string, body []server.Field) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: base + "/guest" + path, Role: server.RoleOwner,
			Rate: server.RateAction, MaxBody: maxBody, Body: body, Handler: a.guestVerb(id)}
	}
	get := func(id, path string) server.Route {
		return server.Route{ID: id, Method: http.MethodGet, Pattern: base + "/guest" + path, Role: server.RoleOwner,
			Rate: server.RateRead, Handler: a.guestVerb(id)}
	}
	join := []server.Field{ssid, {Name: memberPass, Kind: server.KindStr, Max: maxPass},
		{Name: memberHidden, Kind: server.KindBool}, {Name: memberOpen, Kind: server.KindBool}, {Name: memberSave, Kind: server.KindBool}}
	return []server.Route{
		get(RouteGuest, ""), get(RouteGuestSaved, "/saved"),
		post(RouteGuestScan, "/scan", nil), post(RouteGuestConnect, "/connect", nil), post(RouteGuestDisconnect, "/disconnect", nil),
		post(RouteGuestJoin, "/join", join), post(RouteGuestActivate, "/saved/activate", []server.Field{ssid}),
		post(RouteGuestDelete, "/saved/delete", []server.Field{ssid}), post(RouteGuestProbe, "/probe", nil),
		post(RouteGuestOn, "/on", nil), post(RouteGuestOff, "/off", nil),
	}
}

// guestVerb is one guest route; a change runs alone and is audited.
func (a *Area) guestVerb(id string) server.Handler {
	return func(r *server.Request) server.Answer {
		req := ClientRequest{Op: guestOps[id], SSID: r.Body.Str(memberSSID), Pass: r.Body.Str(memberPass),
			Hidden: r.Body.Bool(memberHidden), Open: r.Body.Bool(memberOpen), Save: r.Body.Bool(memberSave)}
		if id != RouteGuest && id != RouteGuestSaved {
			if !a.mu.TryLock() {
				return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another Wi-Fi change runs", RetryAfterS: 1}}
			}
			defer a.mu.Unlock()
			a.guest.Audit(auditGuest, []string{id})
		}
		v, err := a.guest.Call(r.Ctx, req)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		return server.Answer{Body: v}
	}
}
