//go:build !router

// Package netmode is the network-mode area of the general build's web API (package N-03 part
// 3; orchestrator 2026-12-03): the owner tries router mode from the page. netmode.get shows
// nmb-netd's mode; netmode.set asks for a switch after the password is checked again;
// netmode.confirm keeps it. nmbd holds no capability: the area only formats, nmb-netd decides,
// and a switch nobody confirms is undone by nmb-netd on its own (300 s).
package netmode

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteGet     = "netmode.get"
	RouteSet     = "netmode.set"
	RouteConfirm = "netmode.confirm"
	base         = "/api/network/mode"
	confirmPath  = base + "/confirm"
	auditEvent   = "web_network_mode_changed"

	memberMode     = "mode"
	memberLAN      = "lan"
	memberWAN      = "wan"
	memberDMZ      = "dmz"
	memberPassword = "current_password"
	memberChange   = "change_id"
	maxPassword    = 128
	maxBody        = 2048
)

// Request is one switch or confirm for nmb-netd.
type Request struct {
	Confirm             bool
	Mode, LAN, WAN, DMZ string
	ChangeID            string
}

// Reply is nmb-netd's answer: applied, or a refusal code.
type Reply struct {
	Applied   bool   `json:"applied"`
	Code      string `json:"reason,omitempty"`
	ChangeID  string `json:"change_id,omitempty"`
	ConfirmBy int64  `json:"confirm_by_ts,omitempty"`
}

// Deps are the area's outside parts.
type Deps struct {
	Status func(ctx context.Context) (any, error)              // nmb-netd's mode and firewall part
	Call   func(ctx context.Context, r Request) (Reply, error) // nmb-netd's verbs
	ID     func() (string, error)                              // a fresh change id
	Audit  func(event string, names []string)                  // nil: none
	Net    netCall                                             // the settings verbs (nil: no settings routes)
	Part   func(ctx context.Context, name string) (any, error) // a part of nmb-netd's status (nil: no USB routes)
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the network-mode area.
type Area struct {
	d  Deps
	mu sync.Mutex // one switch at a time from the page
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.Call == nil || d.ID == nil {
		return nil, errors.New("netmode area: status, call and id are needed")
	}
	return &Area{d: d}, nil
}

func linkField(name string) server.Field {
	return server.Field{Name: name, Kind: server.KindStr, Min: 1, Max: 15, Check: linkName}
}

// linkName is the ifname grammar (F-04d 4.0.2); nmb-netd checks it again.
func linkName(s string) bool {
	for i := range len(s) {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c == '@' || c == ':'
		if !ok {
			return false
		}
	}
	return s != "." && s != ".."
}

// Register adds the area's routes: owner only; the writes are action-rated with the password.
func (a *Area) Register(r Registrar) error {
	routes := []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSet, Method: http.MethodPost, Pattern: base, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: memberMode, Kind: server.KindEnum, Required: true, Enum: []string{"standalone", "router"}},
				linkField(memberLAN), linkField(memberWAN), linkField(memberDMZ),
				{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}, Handler: a.serveSet},
		{ID: RouteConfirm, Method: http.MethodPost, Pattern: confirmPath, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: memberChange, Kind: server.KindStr, Required: true, Min: 1, Max: 64, Check: linkName}}, Handler: a.serveConfirm},
	}
	if a.d.Net != nil {
		routes = append(routes, a.settingsRoutes()...)
		routes = append(routes, a.macRoutes()...)
		routes = append(routes, a.portRoutes()...)
		routes = append(routes, a.dnsRoutes()...)
	}
	if a.d.Net != nil && a.d.Part != nil {
		routes = append(routes, a.usbRoutes()...)
	}
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func (a *Area) serveGet(r *server.Request) server.Answer {
	st, err := a.d.Status(r.Ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: st}
}

func (a *Area) serveSet(r *server.Request) server.Answer {
	pw := []byte(r.Body.Str(memberPassword))
	defer clear(pw)
	req := Request{Mode: r.Body.Str(memberMode), LAN: r.Body.Str(memberLAN), WAN: r.Body.Str(memberWAN), DMZ: r.Body.Str(memberDMZ)}
	if e := shape(req); e != nil {
		return server.Answer{Err: e}
	}
	if !a.mu.TryLock() {
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another mode change runs", RetryAfterS: 1}}
	}
	defer a.mu.Unlock()
	if refusal := loginRefusal(r.Confirm(pw)); refusal != nil {
		return server.Answer{Err: refusal}
	}
	id, err := a.d.ID()
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeInternal, Detail: "no change id"}}
	}
	req.ChangeID = id
	return a.call(r.Ctx, req, RouteSet)
}

// shape: router mode needs the LAN and the WAN; standalone takes no link.
func shape(q Request) *server.Error {
	links := q.LAN != "" || q.WAN != "" || q.DMZ != ""
	switch {
	case q.Mode == "router" && q.LAN == "":
		return &server.Error{Code: server.CodeMissingField, Detail: "router mode needs the LAN link", Params: map[string]any{"field": memberLAN}}
	case q.Mode == "router" && q.WAN == "":
		return &server.Error{Code: server.CodeMissingField, Detail: "router mode needs the WAN link", Params: map[string]any{"field": memberWAN}}
	case q.Mode != "router" && links:
		return &server.Error{Code: server.CodeInvalid, Detail: "links go with router mode only"}
	}
	return nil
}

func (a *Area) serveConfirm(r *server.Request) server.Answer {
	return a.call(r.Ctx, Request{Confirm: true, ChangeID: r.Body.Str(memberChange)}, RouteConfirm)
}

func (a *Area) call(ctx context.Context, q Request, id string) server.Answer {
	rep, err := a.d.Call(ctx, q)
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	case rep.Code == "confirm_pending":
		return server.Answer{Err: &server.Error{Code: "busy", Detail: "another change waits for its confirm", Params: map[string]any{"reason": rep.Code}}}
	case !rep.Applied:
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the network daemon refused",
			Issues: []server.Issue{{Field: memberMode, Code: codeWord(rep.Code)}}}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, []string{id, q.Mode})
	}
	rep.ChangeID = q.ChangeID
	return server.Answer{Body: rep}
}

// codeWord keeps a daemon's code to the code grammar (lower case, digits, "_"); else "refused".
func codeWord(s string) string {
	if s == "" || len(s) > 40 {
		return "refused"
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return "refused"
		}
	}
	return s
}

func loginRefusal(ans lite.LoginAnswer) *server.Error {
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
