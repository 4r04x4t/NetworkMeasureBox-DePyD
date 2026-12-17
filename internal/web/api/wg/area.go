//go:build !router

// Package wg is the WireGuard area of the general build's web API (brief N-13 6.2, F-04e
// wg.*; this slice): wg.status shows the server and its peers; wg.toggle starts or stops it;
// wg.peer.add makes a peer and answers its client profile and QR code once, after the owner's
// password is checked again; wg.peer.delete revokes a peer. Owner only. nmbd holds no right:
// it formats what nmb-wg says over its control socket, and nmb-wg decides.
package wg

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteStatus      = "wg.status"
	RouteToggle      = "wg.toggle"
	RouteAdd         = "wg.peer.add"
	RouteDelete      = "wg.peer.delete"
	RouteSave        = "wg.save"
	RouteSuggestions = "wg.endpoint_suggestions"
	base             = "/api/wg"
	auditToggle      = "web_wg_toggled"
	auditAdd         = "web_wg_peer_added"
	auditDelete      = "web_wg_peer_removed"
	auditSave        = "web_wg_settings_saved"
	memberPW         = "current_password"
	maxPassword      = 128
	maxBody          = 1024
)

// EndpointSuggestion is one candidate public endpoint for WireGuard clients.
type EndpointSuggestion struct {
	Endpoint string `json:"endpoint"`
	Source   string `json:"source"` // configured, dyndns, upnp, local_ip
}

// Reply is the service's answer (ctlproto.Reply's fields the area reads).
type Reply struct {
	OK      bool
	Code    string
	Applied *bool
	Status  json.RawMessage
	Issued  json.RawMessage
}

// Deps are the area's outside parts.
type Deps struct {
	Call  func(ctx context.Context, verb, name, endpoint, publicKey string) (Reply, error)
	Audit func(event string, names []string) // nil: none
	// Save sends settings.set with the change as JSON (nil: the route answers unavailable).
	Save        func(ctx context.Context, change json.RawMessage) (Reply, error)
	Suggestions func(ctx context.Context) ([]EndpointSuggestion, error)
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the WireGuard area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Call == nil {
		return nil, errors.New("wg area: call is needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	name := server.Field{Name: "name", Kind: server.KindStr, Required: true, Min: 1, Max: 32, Check: name32}
	for _, rt := range []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		{ID: RouteSuggestions, Method: http.MethodGet, Pattern: base + "/endpoint-suggestions", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveSuggestions},
		{ID: RouteToggle, Method: http.MethodPost, Pattern: base + "/state", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "state", Kind: server.KindEnum, Required: true, Enum: []string{"on", "off"}}}, Handler: a.serveToggle},
		{ID: RouteAdd, Method: http.MethodPost, Pattern: base + "/peers", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{name, {Name: "endpoint", Kind: server.KindStr, Max: 260},
				{Name: "public_key", Kind: server.KindStr, Max: 44},
				{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveAdd},
		{ID: RouteDelete, Method: http.MethodPost, Pattern: base + "/peers/delete", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{name}, Handler: a.serveDelete},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/settings", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "port", Kind: server.KindInt, Required: true, Min: 1, Max: 65535},
				{Name: "subnet", Kind: server.KindStr, Required: true, Min: 9, Max: 18},
				{Name: "subnet_ipv6", Kind: server.KindStr, Max: 43},
				{Name: "dns", Kind: server.KindStrList, Min: 2, Max: 39, MaxItems: 4},
				{Name: "public_endpoint", Kind: server.KindStr, Max: 260}}, Handler: a.serveSave},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// name32 is F-04e's name32.
func name32(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '_' || s[0] == '-' {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the WireGuard service does not answer"}}
}

func (a *Area) serveStatus(r *server.Request) server.Answer {
	rep, err := a.d.Call(r.Ctx, "status", "", "", "")
	var v View
	if err != nil || !rep.OK || json.Unmarshal(rep.Status, &v) != nil || !v.clean() {
		return unavailable()
	}
	v.Suggestion = suggestion(r.Local, v)
	return server.Answer{Body: v}
}

var tailscaleRange = netip.MustParsePrefix("100.64.0.0/10")

// suggestion is the endpoint the page offers when no public endpoint is set (brief N-13 4.7):
// the box's own address this request arrived on, so a device in the box's own network dials
// the box directly. Never a loopback, tunnel or Tailscale address; IPv6 in brackets.
func suggestion(local netip.Addr, v View) string {
	if v.Endpoint != "" {
		return v.Endpoint
	}
	if !local.IsValid() || local.IsLoopback() || local.IsUnspecified() || local.IsLinkLocalUnicast() || tailscaleRange.Contains(local) {
		return ""
	}
	for _, s := range []string{v.Subnet4, v.Subnet6} {
		if p, err := netip.ParsePrefix(s); err == nil && p.Masked().Contains(local) {
			return ""
		}
	}
	if local.Is6() {
		return "[" + local.String() + "]"
	}
	return local.String()
}

func (a *Area) serveToggle(r *server.Request) server.Answer {
	st := r.Body.Str("state")
	verb := "stop"
	if st == "on" {
		verb = "start"
	}
	rep, err := a.d.Call(r.Ctx, verb, "", "", "")
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "state")
	}
	a.audit(auditToggle, RouteToggle, st)
	return a.serveStatus(r)
}

// Issued is the one-time answer of an add: the profile and its QR code as a data URI.
type Issued struct {
	Name      string `json:"name"`
	Applied   bool   `json:"applied"`
	DeviceKey bool   `json:"device_key"`
	Profile   string `json:"profile"`
	QR        string `json:"qr_png"`
}

type issuedRec struct {
	Name    string `json:"name"`
	Applied bool   `json:"applied"`
	OwnKey  bool   `json:"device_key"`
	Profile string `json:"profile"`
	QRPNG   []byte `json:"qr_png"`
}

func (a *Area) serveAdd(r *server.Request) server.Answer {
	pw := []byte(r.Body.Str(memberPW))
	if refusal := LoginRefusal(r.Confirm(pw)); refusal != nil {
		return server.Answer{Err: refusal}
	}
	clear(pw)
	rep, err := a.d.Call(r.Ctx, "peer.add", r.Body.Str("name"), r.Body.Str("endpoint"), r.Body.Str("public_key"))
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "name")
	}
	var rec issuedRec
	if json.Unmarshal(rep.Issued, &rec) != nil || rec.Profile == "" || len(rec.QRPNG) == 0 {
		return unavailable()
	}
	a.audit(auditAdd, RouteAdd, rec.Name)
	return server.Answer{Body: Issued{Name: rec.Name, Applied: rec.Applied, DeviceKey: rec.OwnKey, Profile: rec.Profile,
		QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(rec.QRPNG)}}
}

func (a *Area) serveDelete(r *server.Request) server.Answer {
	rep, err := a.d.Call(r.Ctx, "peer.delete", r.Body.Str("name"), "", "")
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return refusal(rep.Code, "name")
	}
	a.audit(auditDelete, RouteDelete, r.Body.Str("name"))
	return server.Answer{Body: map[string]bool{"applied": rep.Applied != nil && *rep.Applied}}
}

// change is the settings.set member (svc.Change's form).
type change struct {
	Port           int64    `json:"port"`
	Subnet4        string   `json:"subnet"`
	Subnet6        string   `json:"subnet_ipv6"`
	DNS            []string `json:"dns"`
	PublicEndpoint string   `json:"public_endpoint"`
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	if a.d.Save == nil {
		return unavailable()
	}
	dns := r.Body.List("dns")
	if dns == nil {
		dns = []string{}
	}
	raw, _ := json.Marshal(change{Port: r.Body.Int("port"), Subnet4: r.Body.Str("subnet"), Subnet6: r.Body.Str("subnet_ipv6"),
		DNS: dns, PublicEndpoint: r.Body.Str("public_endpoint")})
	rep, err := a.d.Save(r.Ctx, raw)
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

// refusal maps the service's code to the answer (brief N-13 4.4, F-04e 4.8).
func refusal(code, field string) server.Answer {
	e := &server.Error{Code: code, Detail: "the WireGuard service refused"}
	switch code {
	case "invalid":
		e.Issues = []server.Issue{{Field: field, Code: server.CodeInvalid}}
	case "port_reserved":
		e.Code, e.Issues = server.CodeInvalid, []server.Issue{{Field: "port", Code: server.CodeRange}}
	case "peers_exist":
		e.Code, e.Params = "conflict", map[string]any{"reason": code}
		e.Issues = []server.Issue{{Field: "subnet", Code: code}}
	case "removing", "register_invalid":
		e.Code, e.Params = "conflict", map[string]any{"reason": code}
	case "exists", "full", "not_configured", "not_supported", "not_found", "busy":
	case "apply_failed", "readback_mismatch", "save_failed", "foreign_link", "timeout", "permission":
		e.Code, e.Params = "apply_failed", map[string]any{"reason": code}
	default:
		e.Code = server.CodeInternal
	}
	if code == "not_configured" {
		e.Params = map[string]any{"key": "wireguard.public_endpoint"}
	}
	return server.Answer{Err: e}
}

// LoginRefusal maps a password re-check to its error (nil: confirmed); the OpenVPN area shares it.
func LoginRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked", RetryAfterS: seconds(ans.Retry)}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	case lite.LoginNoLogin:
		return &server.Error{Code: server.CodeNotConfigured, Detail: "no login is set on this box"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}

func seconds(d time.Duration) int64 { return max(int64((d+time.Second-1)/time.Second), 1) }

func (a *Area) serveSuggestions(r *server.Request) server.Answer {
	if a.d.Suggestions == nil {
		return server.Answer{Body: map[string]any{"suggestions": []EndpointSuggestion{}}}
	}
	list, err := a.d.Suggestions(r.Ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: err.Error()}}
	}
	if list == nil {
		list = []EndpointSuggestion{}
	}
	return server.Answer{Body: map[string]any{"suggestions": list}}
}
