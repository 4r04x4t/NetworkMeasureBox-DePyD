//go:build !router

package wifi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"nmb/internal/web/server"
)

// The captive portal routes of the guest link (package GAPS-6 item 6, roadmap 6B.6), for the
// logged-in owner only. The portal's page is foreign content: it is fetched by nmb-netd over the
// Wi-Fi link (the portal sees the box), kept here for one frame and served only as a sandboxed
// document (server.Document.Sandbox: no script, no form, no request). The user types into the
// Web UI's own form; the box sends those values into the portal's form once. The values are
// never logged, audited or answered. The relay, the saved login and the automatic re-login are
// not offered until tested on a real portal (netd answers not_offered).
const (
	RoutePortal       = "wifi.guest.portal"
	RoutePortalPage   = "wifi.guest.portal.page"
	RoutePortalFrame  = "wifi.guest.portal.frame"
	RoutePortalSubmit = "wifi.guest.portal.submit"
	RoutePortalAuto   = "wifi.guest.portal.auto"
	RoutePortalForget = "wifi.guest.portal.forget"
	auditPortal       = "web_wifi_portal"
	memberForm        = "form"
	memberValues      = "values"
	memberOn          = "on"
	maxValues         = 3000
	maxFields         = 16
	maxFieldBytes     = 256
)

// PortalRequest is one portal verb for nmb-netd (netdsvc.PortalRequest).
type PortalRequest struct {
	Op     string
	Form   int
	Values map[string]string
	Save   bool
	On     bool
}

// PortalCall runs one verb: the answer for the page, and the raw portal page (portal.page only).
type PortalCall func(ctx context.Context, r PortalRequest) (answer any, page []byte, err error)

type portalArea struct {
	call  PortalCall
	audit func(event string, names []string)
	mu    sync.Mutex
	page  []byte // the last page fetched, for the frame
}

// WithPortal adds the captive portal routes.
func (a *Area) WithPortal(call PortalCall, audit func(event string, names []string)) error {
	if call == nil || audit == nil {
		return errors.New("wifi area: the portal needs a call and an audit")
	}
	a.portal = &portalArea{call: call, audit: audit}
	return nil
}

func (a *Area) portalRoutes() []server.Route {
	p := a.portal
	if p == nil {
		return nil
	}
	path := base + "/guest/portal"
	post := func(id, sub string, body []server.Field, h server.Handler) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: path + sub, Role: server.RoleOwner,
			Rate: server.RateAction, MaxBody: maxValues + maxBody, Body: body, Handler: h}
	}
	submit := []server.Field{{Name: memberForm, Kind: server.KindInt, Min: 0, Max: 7},
		{Name: memberValues, Kind: server.KindStr, Max: maxValues}, {Name: memberSave, Kind: server.KindBool}}
	return []server.Route{
		{ID: RoutePortal, Method: http.MethodGet, Pattern: path, Role: server.RoleOwner, Rate: server.RateRead,
			Handler: p.verb("portal.status")},
		{ID: RoutePortalFrame, Method: http.MethodGet, Pattern: path + "/frame", Role: server.RoleOwner, Rate: server.RateRead,
			Handler: p.frame},
		post(RoutePortalPage, "/page", nil, p.verb("portal.page")),
		post(RoutePortalSubmit, "/submit", submit, p.verb("portal.submit")),
		post(RoutePortalAuto, "/auto", []server.Field{{Name: memberOn, Kind: server.KindBool}}, p.verb("portal.auto")),
		post(RoutePortalForget, "/forget", nil, p.verb("portal.forget")),
	}
}

func (p *portalArea) verb(op string) server.Handler {
	return func(r *server.Request) server.Answer {
		req := PortalRequest{Op: op}
		if op == "portal.submit" {
			vals, ok := portalValues(r.Body.Str(memberValues))
			if !ok {
				return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "values: an object of short texts"}}
			}
			req.Form, req.Values, req.Save = int(r.Body.Int(memberForm)), vals, r.Body.Bool(memberSave)
		}
		req.On = r.Body.Bool(memberOn)
		if op != "portal.status" {
			p.audit(auditPortal, []string{op}) // the verb only: never a value
		}
		v, page, err := p.call(r.Ctx, req)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		if op == "portal.page" {
			p.mu.Lock()
			p.page = page
			p.mu.Unlock()
		}
		return server.Answer{Body: v}
	}
}

// frame serves the last portal page as a sandboxed document.
func (p *portalArea) frame(*server.Request) server.Answer {
	p.mu.Lock()
	b := p.page
	p.mu.Unlock()
	if len(b) == 0 {
		return server.Answer{Err: &server.Error{Code: server.CodeNotFound, Detail: "no portal page fetched"}}
	}
	return server.Answer{Body: server.Document{Type: server.DocHTML, Inline: true, Sandbox: true, Bytes: b}}
}

// portalValues reads the user's values: a JSON object of at most maxFields short texts.
func portalValues(s string) (map[string]string, bool) {
	if s == "" {
		return map[string]string{}, true
	}
	var m map[string]string
	if json.Unmarshal([]byte(s), &m) != nil || len(m) > maxFields {
		return nil, false
	}
	for k, v := range m {
		if k == "" || len(k) > maxFieldBytes || len(v) > maxFieldBytes {
			return nil, false
		}
	}
	return m, true
}
