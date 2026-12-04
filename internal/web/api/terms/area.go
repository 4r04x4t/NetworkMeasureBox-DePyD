//go:build !router

// Package terms is the owner's acceptance of the speed test services' terms on the general
// build's web page (package TERMS; owner 2026-12-04: "put to software: Ookla and RTR terms
// accepting"). The page shows each service's state and terms; accepting, installing and
// withdrawing are the owner's (a session, CSRF, the password again) and each writes an audit
// line. Nothing is ever accepted without the owner's request; no state defaults to accepted.
//
// Ookla: the acceptance is the very record nmbd --ookla-accept writes (nmbd's state folder);
// the install and the program's removal are the system actions helper's fixed Ookla actions
// (internal/sysact): nmbd itself holds no right and runs no program.
package terms

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"nmb/internal/speed/ookla"
	"nmb/internal/sysact"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids, audit events and fixed words.
const (
	RouteState         = "speed.terms.get"
	RouteOoklaAccept   = "speed.terms.ookla.accept"
	RouteOoklaInstall  = "speed.terms.ookla.install"
	RouteOoklaWithdraw = "speed.terms.ookla.withdraw"
	auditOoklaAccept   = "web_ookla_accept"
	auditOoklaInstall  = "web_ookla_install"
	auditOoklaWithdraw = "web_ookla_withdraw"
	base               = "/api/speed/terms"
	memberPW           = "current_password"
	memberConfirm      = "confirm"
	confirmWithdraw    = "withdraw"
	maxBody            = 512
	codeTermsRequired  = "terms_required"
)

// The states of a service's terms (data, never text).
const (
	StateNotAccepted = "not_accepted"
	StateAccepted    = "accepted"
	StateInstalled   = "installed"
	StateRunning     = "running"
)

// OoklaState is what the box holds for Ookla: the acceptance record (valid for the pinned
// version), the install record and whether nmb-ookla.service answers.
type OoklaState struct {
	Accepted   bool
	AcceptedAt time.Time
	Installed  bool
	Running    bool
}

// Deps are the area's outside parts.
type Deps struct {
	OoklaState    func() OoklaState
	OoklaAccept   func(at time.Time) error // writes the acceptance record (as --ookla-accept)
	OoklaWithdraw func() error             // removes the acceptance and install records
	Result        func(action string) (sysact.Result, error)
	Helper        func() bool          // the system actions helper is installed
	Write         func(b []byte) error // the helper's request file (atomic)
	Random        func(p []byte) error
	Now           func() time.Time
	Audit         func(event string, names []string)
	RTR           RTRDeps  // the zero value: no RTR card (a build without the engine)
	OONI          OONIDeps // the zero value: no OONI card
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the terms area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.OoklaState == nil || d.OoklaAccept == nil || d.OoklaWithdraw == nil || d.Result == nil || d.Helper == nil ||
		d.Write == nil || d.Random == nil || d.Now == nil || d.Audit == nil {
		return nil, errors.New("terms area: ookla, result, helper, write, random, clock and audit are needed")
	}
	if err := d.RTR.check(); err != nil {
		return nil, err
	}
	if err := d.OONI.check(); err != nil {
		return nil, err
	}
	return &Area{d: d}, nil
}

func pw() server.Field {
	return server.Field{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}
}

func yes(name string) server.Field {
	return server.Field{Name: name, Kind: server.KindBool, Required: true}
}

func get(id, p string, h server.Handler) server.Route {
	return server.Route{ID: id, Method: http.MethodGet, Pattern: p, Role: server.RoleOwner, Rate: server.RateRead, Handler: h}
}

func post(id, p string, h server.Handler, b ...server.Field) server.Route {
	return server.Route{ID: id, Method: http.MethodPost, Pattern: p, Role: server.RoleOwner, Rate: server.RateAction,
		MaxBody: maxBody, Body: b, Handler: h}
}

// Register adds the routes. Every route is the owner's.
func (a *Area) Register(r Registrar) error {
	routes := []server.Route{
		get(RouteState, base, a.serveState),
		post(RouteOoklaAccept, base+"/ookla/accept", a.serveOoklaAccept, yes("personal_use"), yes("licence"), yes("privacy"), pw()),
		post(RouteOoklaInstall, base+"/ookla/install", a.serveOoklaInstall, pw()),
		post(RouteOoklaWithdraw, base+"/ookla/withdraw", a.serveOoklaWithdraw,
			server.Field{Name: memberConfirm, Kind: server.KindEnum, Required: true, Enum: []string{confirmWithdraw}}, pw()),
	}
	routes = append(routes, a.rtrRoutes()...)
	routes = append(routes, a.ooniRoutes()...)
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// Links are Ookla's documents.
type Links struct {
	EULA    string `json:"eula"`
	Terms   string `json:"terms"`
	Privacy string `json:"privacy"`
}

// OoklaView is the Ookla card's record.
type OoklaView struct {
	State          string         `json:"state"`
	Version        string         `json:"version"`
	SummaryVersion int            `json:"summary_version"`
	AcceptedAt     string         `json:"accepted_at,omitempty"`
	Links          Links          `json:"links"`
	Helper         string         `json:"helper"` // ok, missing
	Install        *sysact.Result `json:"install,omitempty"`
	Withdraw       *sysact.Result `json:"withdraw,omitempty"`
}

// View is the page's record.
type View struct {
	Ookla OoklaView `json:"ookla"`
	RTR   *RTRView  `json:"rtr,omitempty"`
	OONI  *OONIView `json:"ooni,omitempty"`
	Now   int64     `json:"now"`
}

func ooklaWord(s OoklaState) string {
	switch {
	case !s.Accepted:
		return StateNotAccepted
	case s.Installed && s.Running:
		return StateRunning
	case s.Installed:
		return StateInstalled
	}
	return StateAccepted
}

func (a *Area) last(action string) *sysact.Result {
	r, err := a.d.Result(action)
	if err != nil {
		return nil
	}
	return &r
}

func (a *Area) helper() string {
	if a.d.Helper() {
		return "ok"
	}
	return "missing"
}

func (a *Area) serveState(*server.Request) server.Answer {
	s := a.d.OoklaState()
	v := OoklaView{State: ooklaWord(s), Version: ookla.PinnedVersion, SummaryVersion: ookla.SummaryVersion,
		Links: Links{EULA: ookla.LinkEULA, Terms: ookla.LinkTerms, Privacy: ookla.LinkPrivacy}, Helper: a.helper(),
		Install: a.last(sysact.ActOoklaInstall), Withdraw: a.last(sysact.ActOoklaWithdraw)}
	if s.Accepted && !s.AcceptedAt.IsZero() {
		v.AcceptedAt = s.AcceptedAt.UTC().Format(time.RFC3339)
	}
	return server.Answer{Body: View{Ookla: v, RTR: a.rtrView(), OONI: a.ooniView(), Now: a.d.Now().Unix()}}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func (a *Area) serveOoklaAccept(r *server.Request) server.Answer {
	if !r.Body.Bool("personal_use") || !r.Body.Bool("licence") || !r.Body.Bool("privacy") {
		return refuse(server.CodeInvalid, "every point of the terms must be confirmed")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	if err := a.d.OoklaAccept(a.d.Now()); err != nil {
		return refuse(server.CodeUnavailable, "the acceptance could not be stored")
	}
	a.d.Audit(auditOoklaAccept, []string{ookla.PinnedVersion})
	return server.Answer{Body: map[string]any{"state": StateAccepted}}
}

func (a *Area) serveOoklaInstall(r *server.Request) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	if !a.d.OoklaState().Accepted {
		return refuse(codeTermsRequired, "the terms are not accepted")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	ans := a.ask(sysact.ActOoklaInstall)
	if ans.Err == nil {
		a.d.Audit(auditOoklaInstall, []string{ookla.PinnedVersion})
	}
	return ans
}

// serveOoklaWithdraw removes the records first (the engine stops at once, also without the
// helper), then asks the helper to stop the service and remove the program.
func (a *Area) serveOoklaWithdraw(r *server.Request) server.Answer {
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	if err := a.d.OoklaWithdraw(); err != nil {
		return refuse(server.CodeUnavailable, "the acceptance could not be removed")
	}
	a.d.Audit(auditOoklaWithdraw, []string{ookla.PinnedVersion})
	if !a.d.Helper() {
		return server.Answer{Body: map[string]any{"state": StateNotAccepted, "helper": "missing"}}
	}
	return a.ask(sysact.ActOoklaWithdraw)
}

// ask writes the helper's request; the answer names its id for the page to wait on.
func (a *Area) ask(action string) server.Answer {
	id, err := a.newID()
	if err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	b, _ := json.Marshal(sysact.Want{Action: action, ID: id, At: a.d.Now().Unix()})
	if _, err := sysact.ParseWant(b); err != nil { // the helper's own rule, checked before writing
		return refuse(server.CodeInvalid, "request refused")
	}
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": id}}
}

func (a *Area) newID() (string, error) {
	var p [8]byte
	if err := a.d.Random(p[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(p[:]), nil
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
