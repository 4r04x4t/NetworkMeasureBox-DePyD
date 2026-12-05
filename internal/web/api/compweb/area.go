//go:build !router

// Package compweb is the web API of the optional parts (package COMP), owner only: the
// catalog with the root helper's last published states, and one action (install, remove,
// enable, disable) on one catalog id. Install and remove need the owner's password again. nmbd
// holds no right: it writes one small request file; nmb-components-apply does the work.
package compweb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	comp "nmb/internal/components"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and fixed words.
const (
	RouteState   = "system.components.get"
	RouteAction  = "system.components.action"
	RouteRefresh = "system.components.refresh"
	auditPrefix  = "web_components_"
	memberPW     = "current_password"
	maxBody      = 512
)

// Deps are the area's outside parts.
type Deps struct {
	Report func() (comp.Report, error) // the helper's published report
	Helper func() bool                 // the helper is installed
	Write  func(b []byte) error        // the request file (atomic)
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the components page's API.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Report == nil || d.Helper == nil || d.Write == nil || d.Random == nil || d.Now == nil || d.Audit == nil {
		return nil, errors.New("components area: report, helper, write, random, clock and audit are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes; every route is the owner's.
func (a *Area) Register(r Registrar) error {
	ids := []string{}
	for _, c := range comp.Catalog() {
		if c.Installable() {
			ids = append(ids, c.ID)
		}
	}
	for _, rt := range []server.Route{
		{ID: RouteState, Method: http.MethodGet, Pattern: "/api/system/components", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveState},
		{ID: RouteAction, Method: http.MethodPost, Pattern: "/api/system/components", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{
				{Name: "component", Kind: server.KindEnum, Required: true, Enum: ids},
				{Name: "action", Kind: server.KindEnum, Required: true, Enum: comp.Actions},
				{Name: memberPW, Kind: server.KindStr, Min: 1, Max: 128},
			}, Handler: a.serveAction},
		{ID: RouteRefresh, Method: http.MethodPost, Pattern: "/api/system/components/refresh", Role: server.RoleOwner, Rate: server.RateAction, Handler: a.serveRefresh},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// Entry is one component of the page: the catalog's facts and the helper's state, if read.
type Entry struct {
	ID          string     `json:"id"`
	Recommended bool       `json:"recommended"`
	Delegated   string     `json:"delegated,omitempty"`
	Packages    []string   `json:"packages,omitempty"`
	Program     string     `json:"program,omitempty"`
	Item        *comp.Item `json:"item,omitempty"` // absent until the helper published states
}

// View is the page's record.
type View struct {
	Helper     string       `json:"helper"` // ok, missing
	Family     string       `json:"family,omitempty"`
	Components []Entry      `json:"components"`
	Last       *comp.Report `json:"last,omitempty"`
	Now        int64        `json:"now"`
}

func (a *Area) helper() string {
	if a.d.Helper() {
		return "ok"
	}
	return "missing"
}

func (a *Area) serveState(*server.Request) server.Answer {
	v := View{Helper: a.helper(), Now: a.d.Now().Unix()}
	rep, err := a.d.Report()
	if err == nil {
		v.Family, v.Last = rep.Family, &rep
	}
	for _, c := range comp.Catalog() {
		e := Entry{ID: c.ID, Recommended: c.Recommended, Delegated: c.Delegated, Program: c.Program, Packages: c.Packages(v.Family)}
		if err == nil {
			e.Item = itemOf(rep.Items, c.ID)
		}
		v.Components = append(v.Components, e)
	}
	if v.Last != nil {
		v.Last.Items = nil // carried per component
	}
	return server.Answer{Body: v}
}

// itemOf is the report's last item for id, or nil.
func itemOf(items []comp.Item, id string) *comp.Item {
	var it *comp.Item
	for i := range items {
		if items[i].ID == id {
			it = &items[i]
		}
	}
	return it
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

// ask writes the request; the answer names its id for the page to wait on.
func (a *Area) ask(w comp.Want) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	var p [8]byte
	if a.d.Random(p[:]) != nil {
		return refuse(server.CodeInternal, "no random")
	}
	w.RID, w.At = hex.EncodeToString(p[:]), a.d.Now().Unix()
	b, _ := json.Marshal(w)
	if _, err := comp.ParseWant(b); err != nil { // the helper's own rule, checked before writing
		return refuse(server.CodeInvalid, "request refused")
	}
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": w.RID}}
}

func (a *Area) serveRefresh(*server.Request) server.Answer {
	return a.ask(comp.Want{Action: comp.ActRefresh})
}

func (a *Area) serveAction(r *server.Request) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	id, act := r.Body.Str("component"), r.Body.Str("action")
	if act == comp.ActInstall || act == comp.ActRemove {
		pw := r.Body.Str(memberPW)
		if pw == "" {
			return refuse(server.CodeInvalid, "current_password is required")
		}
		if e := loginRefusal(r.Confirm([]byte(pw))); e != nil {
			return server.Answer{Err: e}
		}
	}
	ans := a.ask(comp.Want{Action: act, ID: id})
	if ans.Err == nil {
		a.d.Audit(auditPrefix+act, []string{id})
	}
	return ans
}

func loginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins"}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked"}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}
