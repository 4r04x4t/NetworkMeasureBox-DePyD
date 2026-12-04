//go:build !router

package terms

import (
	"errors"
	"time"

	"nmb/internal/web/server"
)

// OONI's routes and audit events (package M-13). The consent is the record in nmbd's state
// folder (internal/ooni); uploading the results to OONI is its own tick, off unless ticked.
const (
	RouteOONIAccept   = "speed.terms.ooni.accept"
	RouteOONIInstall  = "speed.terms.ooni.install"
	RouteOONIWithdraw = "speed.terms.ooni.withdraw"
	auditOONIAccept   = "web_ooni_accept"
	auditOONIInstall  = "web_ooni_install"
	auditOONIWithdraw = "web_ooni_withdraw"
	memberRisks       = "risks"
	memberUpload      = "upload"
)

// OONIState is what the box holds for OONI: the consent and the runner's answer.
type OONIState struct {
	Accepted   bool
	AcceptedAt time.Time
	Upload     bool
	Service    bool   // nmb-ooni.service answers
	Program    string // the runner's program state (absent, fetching, ready, bad)
	Failure    string // the last fetch's failure code
}

// OONIDeps are the OONI card's parts; the zero value is a build without OONI.
type OONIDeps struct {
	State    func() OONIState
	Accept   func(at time.Time, upload bool) error // writes the consent record
	Prepare  func() error                          // asks the runner to fetch the pinned program
	Withdraw func() error                          // removes the consent and asks the runner to delete the program
	Version  string
}

func (d OONIDeps) on() bool { return d.State != nil }

func (d OONIDeps) check() error {
	if d.on() && (d.Accept == nil || d.Prepare == nil || d.Withdraw == nil || d.Version == "") {
		return errors.New("terms area: the OONI card needs state, accept, prepare, withdraw and a version")
	}
	return nil
}

// OONIView is the OONI card's record.
type OONIView struct {
	State      string `json:"state"` // not_accepted, accepted, installed
	Version    string `json:"version"`
	AcceptedAt string `json:"accepted_at,omitempty"`
	Upload     bool   `json:"upload"`
	Service    string `json:"service"` // ok, missing
	Program    string `json:"program,omitempty"`
	Failure    string `json:"failure,omitempty"`
}

func (a *Area) ooniRoutes() []server.Route {
	if !a.d.OONI.on() {
		return nil
	}
	return []server.Route{
		post(RouteOONIAccept, base+"/ooni/accept", a.serveOONIAccept, yes(memberRisks),
			server.Field{Name: memberUpload, Kind: server.KindBool}, pw()),
		post(RouteOONIInstall, base+"/ooni/install", a.serveOONIInstall, pw()),
		post(RouteOONIWithdraw, base+"/ooni/withdraw", a.serveOONIWithdraw,
			server.Field{Name: memberConfirm, Kind: server.KindEnum, Required: true, Enum: []string{confirmWithdraw}}, pw()),
	}
}

func (a *Area) ooniView() *OONIView {
	if !a.d.OONI.on() {
		return nil
	}
	s := a.d.OONI.State()
	v := &OONIView{State: StateNotAccepted, Version: a.d.OONI.Version, Service: "missing"}
	if s.Service {
		v.Service, v.Program, v.Failure = "ok", s.Program, s.Failure
	}
	if !s.Accepted {
		return v
	}
	v.State, v.Upload = StateAccepted, s.Upload
	if s.Service && s.Program == "ready" {
		v.State = StateInstalled
	}
	if !s.AcceptedAt.IsZero() {
		v.AcceptedAt = s.AcceptedAt.UTC().Format(time.RFC3339)
	}
	return v
}

func (a *Area) serveOONIAccept(r *server.Request) server.Answer {
	if !r.Body.Bool(memberRisks) {
		return refuse(server.CodeInvalid, "the risks must be confirmed")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	upload := r.Body.Bool(memberUpload)
	if err := a.d.OONI.Accept(a.d.Now(), upload); err != nil {
		return refuse(server.CodeUnavailable, "the consent could not be stored")
	}
	a.d.Audit(auditOONIAccept, []string{a.d.OONI.Version, uploadWord(upload)})
	_ = a.d.OONI.Prepare() // without the runner the card says so; install asks again
	return server.Answer{Body: map[string]any{"state": StateAccepted}}
}

func uploadWord(on bool) string {
	if on {
		return "upload"
	}
	return "no_upload"
}

func (a *Area) serveOONIInstall(r *server.Request) server.Answer {
	if !a.d.OONI.State().Accepted {
		return refuse(codeTermsRequired, "the risks are not accepted")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	if err := a.d.OONI.Prepare(); err != nil {
		return refuse(server.CodeUnavailable, "the OONI runner does not answer")
	}
	a.d.Audit(auditOONIInstall, []string{a.d.OONI.Version})
	return server.Answer{Body: map[string]any{"state": StateAccepted}}
}

// serveOONIWithdraw removes the consent first (nothing runs from then on), then the program.
func (a *Area) serveOONIWithdraw(r *server.Request) server.Answer {
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	if err := a.d.OONI.Withdraw(); err != nil {
		return refuse(server.CodeUnavailable, "the consent could not be removed")
	}
	a.d.Audit(auditOONIWithdraw, []string{a.d.OONI.Version})
	return server.Answer{Body: map[string]any{"state": StateNotAccepted}}
}
