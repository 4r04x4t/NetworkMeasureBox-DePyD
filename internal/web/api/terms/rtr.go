//go:build !router

package terms

import (
	"context"
	"errors"
	"time"

	"nmb/internal/web/server"
)

// RTR's routes and audit events (TERMS slice 2). The acceptance is the consent record of
// nmbd --rtr-accept in nmbd's state folder (internal/speed/rtr); no second store.
const (
	RouteRTRTerms    = "speed.terms.rtr.terms"
	RouteRTRAccept   = "speed.terms.rtr.accept"
	RouteRTRWithdraw = "speed.terms.rtr.withdraw"
	auditRTRAccept   = "web_rtr_accept"
	auditRTRWithdraw = "web_rtr_withdraw"
	codeTermsChanged = "conflict"
	// maxTermsVersion bounds the version the page sends back (RTR's versions are small integers).
	maxTermsVersion = 1 << 31
)

// RTRState is the stored consent of RTR's control service.
type RTRState struct {
	Accepted   bool
	Service    string // the control service's id (its host)
	Version    int64
	URL        string
	AcceptedAt string // RFC 3339 as stored
}

// RTRTerms is the terms version and link RTR's control service gives now.
type RTRTerms struct {
	Version int64  `json:"version"`
	URL     string `json:"url"`
}

// ErrTermsChanged means RTR's current terms are not the version the owner was shown.
var ErrTermsChanged = errors.New("terms: RTR's terms changed")

// RTRDeps are the RTR card's parts; the zero value is a build without the RTR card.
type RTRDeps struct {
	State    func() RTRState
	Terms    func(ctx context.Context) (RTRTerms, error)
	Accept   func(ctx context.Context, shown int64, at time.Time) error // ErrTermsChanged when the version differs
	Withdraw func() error
}

func (d RTRDeps) on() bool { return d.State != nil }

func (d RTRDeps) check() error {
	if d.on() && (d.Terms == nil || d.Accept == nil || d.Withdraw == nil) {
		return errors.New("terms area: the RTR card needs state, terms, accept and withdraw")
	}
	return nil
}

// RTRView is the RTR card's record.
type RTRView struct {
	State      string `json:"state"`
	Service    string `json:"service,omitempty"`
	Version    int64  `json:"version,omitempty"`
	URL        string `json:"url,omitempty"`
	AcceptedAt string `json:"accepted_at,omitempty"`
}

func (a *Area) rtrRoutes() []server.Route {
	if !a.d.RTR.on() {
		return nil
	}
	terms := get(RouteRTRTerms, base+"/rtr/terms", a.serveRTRTerms)
	terms.Rate = server.RateAction // one call to RTR's control service each
	return []server.Route{terms,
		post(RouteRTRAccept, base+"/rtr/accept", a.serveRTRAccept,
			server.Field{Name: "terms_version", Kind: server.KindInt, Required: true, Min: 1, Max: maxTermsVersion}, pw()),
		post(RouteRTRWithdraw, base+"/rtr/withdraw", a.serveRTRWithdraw,
			server.Field{Name: memberConfirm, Kind: server.KindEnum, Required: true, Enum: []string{confirmWithdraw}}, pw()),
	}
}

func (a *Area) rtrView() *RTRView {
	if !a.d.RTR.on() {
		return nil
	}
	s := a.d.RTR.State()
	if !s.Accepted {
		return &RTRView{State: StateNotAccepted, Service: s.Service}
	}
	return &RTRView{State: StateAccepted, Service: s.Service, Version: s.Version, URL: s.URL, AcceptedAt: s.AcceptedAt}
}

func (a *Area) serveRTRTerms(r *server.Request) server.Answer {
	t, err := a.d.RTR.Terms(r.Ctx)
	if err != nil {
		return refuse(server.CodeUnavailable, "RTR's control service did not answer")
	}
	return server.Answer{Body: t}
}

func (a *Area) serveRTRAccept(r *server.Request) server.Answer {
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	err := a.d.RTR.Accept(r.Ctx, r.Body.Int("terms_version"), a.d.Now())
	switch {
	case errors.Is(err, ErrTermsChanged):
		return refuse(codeTermsChanged, "RTR's terms changed; read them again")
	case err != nil:
		return refuse(server.CodeUnavailable, "the acceptance could not be stored")
	}
	a.d.Audit(auditRTRAccept, []string{a.d.RTR.State().Service})
	return server.Answer{Body: map[string]any{"state": StateAccepted}}
}

func (a *Area) serveRTRWithdraw(r *server.Request) server.Answer {
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	svc := a.d.RTR.State().Service
	if err := a.d.RTR.Withdraw(); err != nil {
		return refuse(server.CodeUnavailable, "the acceptance could not be removed")
	}
	a.d.Audit(auditRTRWithdraw, []string{svc})
	return server.Answer{Body: map[string]any{"state": StateNotAccepted}}
}
