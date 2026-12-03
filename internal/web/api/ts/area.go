//go:build !router

// Package ts is the Tailscale area of the general build's web API (package N-15g, brief
// docs/briefs/N-15g.md 4): tailscale.status, and tailscale.up, tailscale.down, tailscale.logout and tailscale.set over the system
// tailscaled's LocalAPI (internal/tailscale). Every route needs the owner; every change is a
// POST (the server checks the CSRF token and the origin), re-checks the session's password
// (Request.Confirm), runs one at a time, and writes one audit line with the member names only.
// The login link is only in tailscale.status (owner); it is never in an audit line or an error.
// Handlers only parse and format.
package ts

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/tailscale"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteStatus = "tailscale.status"
	RouteUp     = "tailscale.up"
	RouteDown   = "tailscale.down"
	RouteLogout = "tailscale.logout"
	RouteSet    = "tailscale.set"
	base        = "/api/tailscale"
)

// Members and codes.
const (
	memberPassword     = "current_password"
	memberExitNode     = "exit_node"
	memberAdvertiseExt = "advertise_exit_node"
	memberRoutes       = "advertise_routes"
	memberAcceptRoutes = "accept_routes"
	maxPassword        = 128
	maxRouteText       = 43 // the longest IPv6 prefix text
	maxNodeID          = 64
	codeNotRunning     = "not_running"
	reasonNotOperator  = "not_tailscale_operator"
	codeRefused        = "upstream"
	issueKeyPrefix     = "tailscale.error."
	auditEvent         = "web_tailscale_changed"
)

// Client is what the area needs of internal/tailscale.Client.
type Client interface {
	Read(ctx context.Context, now time.Time, withLink bool) (tailscale.Status, error)
	SetRunning(ctx context.Context, on bool, now time.Time) error
	Logout(ctx context.Context) error
	Apply(ctx context.Context, c tailscale.Change, now time.Time) error
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Deps are everything the area uses.
type Deps struct {
	Clock  clock.Clock
	Client Client
	// Audit gets one line per accepted change: the event and the route id and member names,
	// never a value. nil: not logged.
	Audit func(event string, names []string)
}

// Area is the Tailscale area.
type Area struct {
	d  Deps
	mu sync.Mutex // one change at a time
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.Client == nil {
		return nil, errors.New("tailscale area: clock and client are needed")
	}
	return &Area{d: d}, nil
}

// Register adds the area's routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range a.routes() {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func (a *Area) routes() []server.Route {
	pw := server.Field{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}
	post := func(id, p string, body []server.Field, h server.Handler) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: base + p, Role: server.RoleOwner,
			Rate: server.RateAction, Body: append(body, pw), MaxBody: 8 << 10, Handler: h}
	}
	set := []server.Field{
		{Name: memberExitNode, Kind: server.KindStr, Min: 0, Max: maxNodeID},
		{Name: memberAdvertiseExt, Kind: server.KindBool},
		{Name: memberRoutes, Kind: server.KindStrList, Min: 1, Max: maxRouteText, MaxItems: tailscale.MaxRoutes},
		{Name: memberAcceptRoutes, Kind: server.KindBool},
	}
	return []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		post(RouteUp, "/up", nil, a.serveUp),
		post(RouteDown, "/down", nil, a.serveDown),
		post(RouteLogout, "/logout", nil, a.serveLogout),
		post(RouteSet, "/set", set, a.serveSet),
	}
}

// serveStatus is tailscale.status: the state, with the login link (owner only, this route).
func (a *Area) serveStatus(r *server.Request) server.Answer {
	st, err := a.d.Client.Read(r.Ctx, a.d.Clock.Wall(), true)
	if errors.Is(err, tailscale.ErrNotRunning) {
		return server.Answer{Body: tailscale.Status{State: tailscale.StateNotRunning}}
	}
	if err != nil {
		code := "status_unreadable"
		return server.Answer{Body: tailscale.Status{State: tailscale.StateError, Code: &code}}
	}
	return server.Answer{Body: st}
}

func (a *Area) serveUp(r *server.Request) server.Answer {
	return a.change(r, RouteUp, nil, func(ctx context.Context) error { return a.d.Client.SetRunning(ctx, true, a.d.Clock.Wall()) })
}

func (a *Area) serveDown(r *server.Request) server.Answer {
	return a.change(r, RouteDown, nil, func(ctx context.Context) error { return a.d.Client.SetRunning(ctx, false, a.d.Clock.Wall()) })
}

func (a *Area) serveLogout(r *server.Request) server.Answer {
	return a.change(r, RouteLogout, nil, a.d.Client.Logout)
}

// serveSet is tailscale.set: the members sent are checked, then applied in one masked change.
func (a *Area) serveSet(r *server.Request) server.Answer {
	ch, names, refusal := parseSet(r.Body)
	if refusal != nil {
		clear([]byte(r.Body.Str(memberPassword)))
		return server.Answer{Err: refusal}
	}
	return a.change(r, RouteSet, names, func(ctx context.Context) error { return a.d.Client.Apply(ctx, ch, a.d.Clock.Wall()) })
}

func parseSet(b server.Values) (tailscale.Change, []string, *server.Error) {
	var ch tailscale.Change
	var names []string
	if b.Has(memberExitNode) {
		v := b.Str(memberExitNode)
		ch.ExitNode, names = &v, append(names, memberExitNode)
	}
	if b.Has(memberAdvertiseExt) {
		v := b.Bool(memberAdvertiseExt)
		ch.AdvertiseExitNode, names = &v, append(names, memberAdvertiseExt)
	}
	if b.Has(memberRoutes) {
		p, err := tailscale.ParseRoutes(b.List(memberRoutes))
		if err != nil {
			return ch, nil, invalid(memberRoutes)
		}
		ch.AdvertiseRoutes, ch.SetRoutes, names = p, true, append(names, memberRoutes)
	}
	if b.Has(memberAcceptRoutes) {
		v := b.Bool(memberAcceptRoutes)
		ch.AcceptRoutes, names = &v, append(names, memberAcceptRoutes)
	}
	if len(names) == 0 {
		return ch, nil, &server.Error{Code: server.CodeMissingField, Detail: "nothing to change"}
	}
	return ch, names, nil
}

func invalid(field string) *server.Error {
	return &server.Error{Code: server.CodeInvalid, Detail: "a member is not valid",
		Issues: []server.Issue{{Field: field, Code: server.CodeInvalid, Key: issueKeyPrefix + server.CodeInvalid}}}
}

// change runs one change: one at a time, the password re-check, the call, the audit line, and
// the state reached as the answer.
func (a *Area) change(r *server.Request, id string, names []string, do func(context.Context) error) server.Answer {
	if !a.mu.TryLock() {
		clear([]byte(r.Body.Str(memberPassword)))
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another Tailscale change runs", RetryAfterS: 1}}
	}
	defer a.mu.Unlock()
	if refusal := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPassword)))); refusal != nil {
		return server.Answer{Err: refusal}
	}
	if err := do(r.Ctx); err != nil {
		return server.Answer{Err: callRefusal(err)}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, append([]string{id}, names...))
	}
	return a.serveStatus(r)
}

// callRefusal maps a call's error to the answer; the daemon's own text is never passed on.
func callRefusal(err error) *server.Error {
	switch {
	case errors.Is(err, tailscale.ErrNotRunning):
		return &server.Error{Code: codeNotRunning, Detail: "tailscaled is not running"}
	case errors.Is(err, tailscale.ErrForbidden):
		return &server.Error{Code: server.CodeForbidden, Detail: "tailscaled does not let nmbd change it (operator not set)",
			Params: map[string]any{"reason": reasonNotOperator}}
	case errors.Is(err, tailscale.ErrBadExitNode):
		return invalid(memberExitNode)
	}
	return &server.Error{Code: codeRefused, Detail: "tailscaled refused the change"}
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
