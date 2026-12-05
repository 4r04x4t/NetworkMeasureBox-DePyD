//go:build !router

// Package wifi is the Wi-Fi area of the general build's web API (briefs N-07a, N-07):
// wifi.status, the wireless interfaces, a station's signal and bit rates, the networks the
// kernel has seen and nmb-netd's own station, for the owner only (the network names around the
// box are personal). No hardware address is ever shown. The station verbs: wifi.scan starts a
// scan; wifi.connect joins the network of the settings ([wifi_uplink], never from the request)
// and wifi.disconnect leaves it, both with the owner's current password, as they may cut a
// link the owner uses. The client routes (client.go, package WIFI-CLIENT) join a network the
// owner picks, with a confirm-or-undo of 300 s, and keep saved networks.
package wifi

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
	RouteStatus     = "wifi.status"
	RouteScan       = "wifi.scan"
	RouteConnect    = "wifi.connect"
	RouteDisconnect = "wifi.disconnect"
	base            = "/api/wifi"
	memberPassword  = "current_password"
	maxPassword     = 128
	maxBody         = 1024
)

// Op runs one station verb in nmb-netd (netdsvc.CallWifiOp) and returns its answer.
type Op func(ctx context.Context, op string) (any, error)

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the Wi-Fi area.
type Area struct {
	read   func(ctx context.Context) (any, error)
	op     Op
	client *Client
	guest  *Client
	portal *portalArea
	mu     sync.Mutex
}

// New makes the area over netd's read and its station verbs (op nil: no station routes).
func New(read func(ctx context.Context) (any, error), op Op) (*Area, error) {
	if read == nil {
		return nil, errors.New("wifi area: a read is needed")
	}
	return &Area{read: read, op: op}, nil
}

// Register adds the area's routes.
func (a *Area) Register(r Registrar) error {
	routes := []server.Route{{ID: RouteStatus, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner,
		Rate: server.RateRead, Handler: a.serve}}
	if a.op != nil {
		pw := []server.Field{{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}
		routes = append(routes,
			server.Route{ID: RouteScan, Method: http.MethodPost, Pattern: base + "/scan", Role: server.RoleOwner, Rate: server.RateAction,
				MaxBody: maxBody, Handler: a.verb(RouteScan, false)},
			server.Route{ID: RouteConnect, Method: http.MethodPost, Pattern: base + "/connect", Role: server.RoleOwner, Rate: server.RateAction,
				MaxBody: maxBody, Body: pw, Handler: a.verb(RouteConnect, true)},
			server.Route{ID: RouteDisconnect, Method: http.MethodPost, Pattern: base + "/disconnect", Role: server.RoleOwner, Rate: server.RateAction,
				MaxBody: maxBody, Body: pw, Handler: a.verb(RouteDisconnect, true)})
	}
	routes = append(routes, a.clientRoutes()...)
	routes = append(routes, a.guestRoutes()...)
	routes = append(routes, a.portalRoutes()...)
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// verb is one station route; password: the owner's current password is checked first.
func (a *Area) verb(op string, password bool) server.Handler {
	return func(r *server.Request) server.Answer {
		if password {
			pw := []byte(r.Body.Str(memberPassword))
			refusal := loginRefusal(r.Confirm(pw))
			clear(pw)
			if refusal != nil {
				return server.Answer{Err: refusal}
			}
		}
		if !a.mu.TryLock() {
			return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another Wi-Fi change runs", RetryAfterS: 1}}
		}
		defer a.mu.Unlock()
		v, err := a.op(r.Ctx, op)
		if err != nil {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		return server.Answer{Body: v}
	}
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

func (a *Area) serve(r *server.Request) server.Answer {
	v, err := a.read(r.Ctx)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: v}
}
