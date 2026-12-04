//go:build !router

// Package ovpn is the OpenVPN area of the general build's web API (brief N-14, part N-14c;
// Python's /api/openvpn/*): ovpn.status shows the server, its clients and netd's word on the
// rules; ovpn.toggle starts or stops it; ovpn.save changes the settings; ovpn.client.add makes
// a client and answers its .ovpn profile once, after the owner's password is checked again (the
// page offers it as a download; the box keeps no client key, so there is no later download);
// ovpn.client.delete revokes a client. Owner only. nmbd holds no right: it formats what
// nmb-ovpn says over its control socket, and nmb-ovpn decides. No profile or key is logged.
package ovpn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteStatus = "ovpn.status"
	RouteToggle = "ovpn.toggle"
	RouteSave   = "ovpn.save"
	RouteAdd    = "ovpn.client.add"
	RouteDelete = "ovpn.client.delete"
	base        = "/api/openvpn"
	auditToggle = "web_ovpn_toggled"
	auditAdd    = "web_ovpn_client_added"
	auditDelete = "web_ovpn_client_removed"
	auditSave   = "web_ovpn_settings_saved"
	memberPW    = "current_password"
	maxPassword = 128
	maxBody     = 1024
	maxName     = 64 // ovpn.MaxName
	// profileMax bounds the profile the service answers (CA, certificate, key, tls-crypt).
	profileMax = 16 << 10
)

// Reply is the service's answer (ctlproto.Reply's fields the area reads).
type Reply struct {
	OK      bool
	Code    string
	Applied *bool
	Status  json.RawMessage
	Issued  json.RawMessage
}

// Request is one control call (ctlproto.Request's fields the area sends).
type Request struct {
	Verb     string
	Name     string
	Endpoint string
	Settings json.RawMessage
}

// Deps are the area's outside parts.
type Deps struct {
	Call  func(ctx context.Context, r Request) (Reply, error)
	Audit func(event string, names []string) // nil: none
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the OpenVPN area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Call == nil {
		return nil, errors.New("ovpn area: call is needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	name := server.Field{Name: "name", Kind: server.KindStr, Required: true, Min: 1, Max: maxName, Check: clientName}
	for _, rt := range []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		{ID: RouteToggle, Method: http.MethodPost, Pattern: base + "/state", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "state", Kind: server.KindEnum, Required: true, Enum: []string{"on", "off"}}}, Handler: a.serveToggle},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/settings", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "proto", Kind: server.KindEnum, Required: true, Enum: []string{"udp", "tcp"}},
				{Name: "port", Kind: server.KindInt, Required: true, Min: 1, Max: 65535},
				{Name: "subnet", Kind: server.KindStr, Required: true, Min: 7, Max: 18},
				{Name: "subnet_ipv6", Kind: server.KindStr, Max: 43},
				{Name: "dns", Kind: server.KindStrList, Min: 2, Max: 39, MaxItems: 4},
				{Name: "public_endpoint", Kind: server.KindStr, Max: 260},
				{Name: "lan_access", Kind: server.KindBool}}, Handler: a.serveSave},
		{ID: RouteAdd, Method: http.MethodPost, Pattern: base + "/clients", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{name, {Name: "endpoint", Kind: server.KindStr, Max: 260},
				{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveAdd},
		{ID: RouteDelete, Method: http.MethodPost, Pattern: base + "/clients/delete", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{name}, Handler: a.serveDelete},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// clientName is ovpn.CheckName's grammar, ^[A-Za-z0-9_-]{1,64}$ (the reserved names are the
// service's to refuse).
func clientName(s string) bool {
	if s == "" || len(s) > maxName {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the OpenVPN service does not answer"}}
}

func (a *Area) serveStatus(r *server.Request) server.Answer {
	rep, err := a.d.Call(r.Ctx, Request{Verb: "status"})
	var v View
	if err != nil || !rep.OK || json.Unmarshal(rep.Status, &v) != nil || !v.clean() {
		return unavailable()
	}
	return server.Answer{Body: v}
}

func (a *Area) serveToggle(r *server.Request) server.Answer {
	st := r.Body.Str("state")
	verb := "stop"
	if st == "on" {
		verb = "start"
	}
	rep, err := a.d.Call(r.Ctx, Request{Verb: verb})
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "state")
	}
	a.audit(auditToggle, RouteToggle, st)
	return a.serveStatus(r)
}

// Issued is the one-time answer of an add: the profile and its download name.
type Issued struct {
	Name     string `json:"name"`
	Profile  string `json:"profile"`
	FileName string `json:"file_name"`
}

func (a *Area) serveAdd(r *server.Request) server.Answer {
	pw := []byte(r.Body.Str(memberPW))
	refused := wg.LoginRefusal(r.Confirm(pw))
	clear(pw)
	if refused != nil {
		return server.Answer{Err: refused}
	}
	rep, err := a.d.Call(r.Ctx, Request{Verb: "client.add", Name: r.Body.Str("name"), Endpoint: r.Body.Str("endpoint")})
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "name")
	}
	var is Issued
	if json.Unmarshal(rep.Issued, &is) != nil || is.Name != r.Body.Str("name") || is.Profile == "" || len(is.Profile) > profileMax {
		return unavailable()
	}
	is.FileName = is.Name + ".ovpn"
	a.audit(auditAdd, RouteAdd, is.Name)
	return server.Answer{Body: is}
}

func (a *Area) serveDelete(r *server.Request) server.Answer {
	rep, err := a.d.Call(r.Ctx, Request{Verb: "client.delete", Name: r.Body.Str("name")})
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "name")
	}
	a.audit(auditDelete, RouteDelete, r.Body.Str("name"))
	return server.Answer{Body: map[string]bool{"applied": rep.Applied != nil && *rep.Applied}}
}

// change is the settings.set member (ovpn.Settings' form; "enabled" stays the service's).
type change struct {
	Proto          string   `json:"proto"`
	Port           int64    `json:"port"`
	Subnet4        string   `json:"subnet"`
	Subnet6        string   `json:"subnet_ipv6,omitempty"`
	DNS            []string `json:"dns"`
	PublicEndpoint string   `json:"public_endpoint"`
	LANAccess      bool     `json:"lan_access"`
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	dns := r.Body.List("dns")
	if dns == nil {
		dns = []string{}
	}
	subnet := r.Body.Str("subnet")
	if !strings.Contains(subnet, "/") {
		subnet += "/24" // Python's form: the network address alone, its size implied
	}
	raw, _ := json.Marshal(change{Proto: r.Body.Str("proto"), Port: r.Body.Int("port"), Subnet4: subnet,
		Subnet6: r.Body.Str("subnet_ipv6"), DNS: dns, PublicEndpoint: r.Body.Str("public_endpoint"), LANAccess: r.Body.Bool("lan_access")})
	rep, err := a.d.Call(r.Ctx, Request{Verb: "settings.set", Settings: raw})
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "settings")
	}
	a.audit(auditSave, RouteSave, "")
	return a.serveStatus(r)
}

func (a *Area) audit(event, route, what string) {
	if a.d.Audit != nil {
		a.d.Audit(event, []string{route, what})
	}
}

// refusal maps the service's code to the answer; the page shows a key per code.
func refusal(code, field string) server.Answer {
	e := &server.Error{Code: code, Detail: "the OpenVPN service refused"}
	switch code {
	case "invalid", "settings_invalid", "name_empty", "name_too_long", "name_chars", "name_reserved":
		e.Code, e.Issues = server.CodeInvalid, []server.Issue{{Field: field, Code: code}}
	case "exists", "full", "not_found":
	case "no_endpoint":
		e.Code, e.Params = server.CodeNotConfigured, map[string]any{"key": "openvpn.public_endpoint"}
	case "not_installed":
		e.Code = "tool_missing"
	case "register_invalid":
		e.Code, e.Params = "conflict", map[string]any{"reason": code}
	default:
		if !wg.Word(code) {
			code = "internal"
		}
		e.Code, e.Params = "apply_failed", map[string]any{"reason": code}
	}
	return server.Answer{Err: e}
}
