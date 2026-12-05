//go:build !router

// Package proxyweb is the forward proxy's area of the general build's web API (brief N-11p):
// its status and counters, and its settings (on/off, user, password, port, allowed target
// ports) after the owner's web password is checked again. The proxy password is hashed here and
// only the hash goes to nmb-proxy; it is never answered. Owner only.
package proxyweb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"nmb/internal/proxy"
	"nmb/internal/pwhash"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteStatus = "proxy.status"
	RouteSave   = "proxy.save"
	base        = "/api/proxy"
	auditSave   = "web_proxy_settings_saved"
	maxBody     = 1024
)

// Deps are the area's outside parts.
type Deps struct {
	Call  func(ctx context.Context, r proxy.CtlRequest) (proxy.CtlReply, error)
	Rand  io.Reader // the salt of the hash
	Audit func(event string, names []string)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the proxy area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Call == nil || d.Rand == nil {
		return nil, errors.New("proxy area: call and rand are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/settings", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: "enabled", Kind: server.KindBool, Required: true},
				{Name: "username", Kind: server.KindStr, Max: proxy.UserMax},
				{Name: "password", Kind: server.KindStr, Max: 128},
				{Name: "port", Kind: server.KindInt, Required: true, Min: 1024, Max: 65535},
				{Name: "ports", Kind: server.KindStrList, Min: 1, Max: 5, MaxItems: proxy.PortsMax},
				{Name: "current_password", Kind: server.KindStr, Required: true, Min: 1, Max: 128}}, Handler: a.serveSave},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the proxy service does not answer"}}
}

func (a *Area) serveStatus(r *server.Request) server.Answer {
	rep, err := a.d.Call(r.Ctx, proxy.CtlRequest{Verb: "status"})
	if err != nil || !rep.OK || rep.Status == nil {
		return unavailable()
	}
	return server.Answer{Body: rep.Status}
}

func issue(field, code string) server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: code, Issues: []server.Issue{{Field: field, Code: code}}}}
}

func (a *Area) serveSave(r *server.Request) server.Answer {
	s, pw, bad := readSave(r)
	if bad != nil {
		return *bad
	}
	st, err := a.d.Call(r.Ctx, proxy.CtlRequest{Verb: "status"})
	if err != nil || st.Status == nil {
		return unavailable()
	}
	if s.Enabled && pw == "" && (!st.Status.Configured || st.Status.User != s.User) {
		return issue("password", "required") // a new user needs its password
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str("current_password")))); e != nil {
		return server.Answer{Err: e}
	}
	if pw != "" {
		h, err := pwhash.Hash(pw, a.d.Rand)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeInternal, Detail: "no hash"}}
		}
		s.Hash = h
	}
	if !s.Check() && !(s.Hash == "" && st.Status.Configured) {
		return issue("ports", "invalid")
	}
	return a.commitSave(r, &s)
}

// readSave reads the form's settings and new password; the answer is set when the form is refused.
func readSave(r *server.Request) (proxy.Settings, string, *server.Answer) {
	s := proxy.Settings{Enabled: r.Body.Bool("enabled"), User: r.Body.Str("username"), Port: uint16(r.Body.Int("port"))} // #nosec G115 -- 1024..65535
	ports, ok := parsePorts(r.Body.List("ports"))
	pw := r.Body.Str("password")
	var bad server.Answer
	switch {
	case !ok:
		bad = issue("ports", "invalid")
	case s.Enabled && s.User == "":
		bad = issue("username", "required")
	case pw != "" && len(pw) < 8:
		bad = issue("password", "too_short")
	default:
		s.Ports = ports
		return s, pw, nil
	}
	return s, pw, &bad
}

// commitSave hands the checked settings to the proxy service and audits the change.
func (a *Area) commitSave(r *server.Request, s *proxy.Settings) server.Answer {
	rep, err := a.d.Call(r.Ctx, proxy.CtlRequest{Verb: "settings.set", Settings: s})
	if err != nil {
		return unavailable()
	}
	if !rep.OK {
		return issue("settings", rep.Code)
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSave, []string{strconv.FormatBool(s.Enabled)})
	}
	return server.Answer{Body: rep.Status}
}

// parsePorts reads the listed ports (443 when none), each once and in order; false on a bad one.
func parsePorts(list []string) ([]uint16, bool) {
	if len(list) == 0 {
		list = []string{"443"}
	}
	var out []uint16
	for _, p := range list {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || p[0] == '0' {
			return nil, false
		}
		if !slices.Contains(out, uint16(n)) {
			out = append(out, uint16(n))
		}
	}
	return out, true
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
