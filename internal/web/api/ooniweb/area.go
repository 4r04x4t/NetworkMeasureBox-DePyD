//go:build !router

// Package ooniweb is OONI's area of the general build's web API (package M-13; Python
// /api/ooni/{status,run,results}). Owner only; the run is a POST (the server's CSRF check).
// nmbd decides (the owner's consent, the groups, the URL, the upload flag from the consent) and
// asks nmb-ooni.service, which starts the program; nmbd reads the reports the service wrote,
// strictly (internal/ooni), and never writes them.
package ooniweb

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"nmb/internal/ooni"
	"nmb/internal/oonisvc"
	"nmb/internal/web/server"
)

// Route ids and limits.
const (
	RouteStatus      = "ooni.status"
	RouteRun         = "ooni.run"
	RouteResults     = "ooni.results"
	RouteMeasurement = "ooni.measurement"
	base             = "/api/ooni"
	auditRun         = "web_ooni_run"
	resultsMax       = 10
	cacheMax         = 64
	codeTerms        = "terms_required"
	codeBusy         = "busy"
)

// Deps are the area's outside parts.
type Deps struct {
	Consent func() (ooni.Consent, bool) // the owner's valid consent
	Next    func() (time.Time, bool)    // the next weekly run
	Ask     func(req oonisvc.Request) (oonisvc.Response, error)
	Reports Reports
	Stored  Stored          // the history store's measurements; nil: none (the reports are read)
	Started func(id string) // nmbd follows the run to write its event
	Audit   func(event string, names []string)
}

// Reports is the reports folder as nmbd reads it (ooni.Folder).
type Reports interface {
	Runs(max int) ([]ooni.Run, error)
	Measurements(r ooni.Run) ([]ooni.Measurement, error)
}

// Stored is the history store's OONI table (kept 90 days, package GAPS-LAST): a run's
// measurements once read from its reports. ok false: the run is not stored.
type Stored interface {
	Measurements(ctx context.Context, run string) (ms []ooni.Measurement, ok bool, err error)
	Fill(ctx context.Context, run ooni.Run, ms []ooni.Measurement) error
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is OONI's area.
type Area struct {
	d     Deps
	mu    sync.Mutex
	cache map[string]ooni.Summary // a finished run's report does not change
}

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Consent == nil || d.Next == nil || d.Ask == nil || d.Reports == nil || d.Started == nil {
		return nil, errors.New("ooni area: consent, next, ask, reports and started are needed")
	}
	return &Area{d: d, cache: map[string]ooni.Summary{}}, nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base + "/status", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveStatus},
		{ID: RouteRun, Method: http.MethodPost, Pattern: base + "/run", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 4096,
			Body: []server.Field{
				{Name: "group", Kind: server.KindEnum, Enum: ooni.Groups()},
				{Name: "url", Kind: server.KindStr, Max: ooni.TargetMax, Check: targetOK}},
			Handler: a.serveRun},
		{ID: RouteResults, Method: http.MethodGet, Pattern: base + "/results", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveResults},
		{ID: RouteMeasurement, Method: http.MethodGet, Pattern: base + "/measurement", Role: server.RoleOwner, Rate: server.RateRead,
			Query:   []server.Field{{Name: "run", Kind: server.KindStr, Required: true, Min: 16, Max: 16, Check: ooni.ValidID}},
			Handler: a.serveMeasurement},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func targetOK(s string) bool { u, err := ooni.ValidTarget(s); return err == nil && u != "" }

// Status is the status record: the consent, the next weekly run, the runner.
type Status struct {
	Consent bool   `json:"consent"`
	Upload  bool   `json:"upload"`
	Next    string `json:"next,omitempty"` // the next weekly run (with the consent)
	Service string `json:"service"`        // ok, missing
	Program string `json:"program,omitempty"`
	Running string `json:"running,omitempty"`
	Last    string `json:"last,omitempty"`
	Version string `json:"version"`
}

func (a *Area) serveStatus(*server.Request) server.Answer {
	c, ok := a.d.Consent()
	s := Status{Consent: ok, Upload: ok && c.Upload, Service: "missing", Version: ooni.PinnedVersion}
	if at, on := a.d.Next(); on && ok {
		s.Next = at.UTC().Format(time.RFC3339)
	}
	if r, err := a.d.Ask(oonisvc.Request{Op: oonisvc.OpStatus}); err == nil && r.Refused == "" {
		s.Service, s.Program, s.Running, s.Last = "ok", r.Program, r.Running, r.Last
	}
	return server.Answer{Body: s}
}

// serveRun: nothing runs without the owner's valid consent; the upload flag is the consent's
// own (default off), never the request's; one group or, without one, the weekly groups; a URL
// only for the websites group.
func (a *Area) serveRun(r *server.Request) server.Answer {
	c, ok := a.d.Consent()
	if !ok {
		return refuse(codeTerms, "OONI's risks are not accepted")
	}
	groups, url := ooni.ScheduledGroups(), ""
	if r.Body.Has("group") {
		groups = []string{r.Body.Str("group")}
	}
	if r.Body.Has("url") && r.Body.Str("url") != "" {
		if len(groups) != 1 || groups[0] != ooni.GroupWebsites {
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "a URL is for the websites group only",
				Issues: []server.Issue{{Field: "url", Code: server.CodeNotAllowed}}}}
		}
		url, _ = ooni.ValidTarget(r.Body.Str("url")) // checked by the field
	}
	resp, err := a.d.Ask(oonisvc.Request{Op: oonisvc.OpRun, Groups: groups, URL: url, Upload: c.Upload})
	switch {
	case err != nil:
		return refuse(server.CodeUnavailable, "the OONI runner does not answer")
	case resp.Refused == codeBusy:
		return refuse(codeBusy, "a run is in progress")
	case resp.Refused != "" || resp.RunID == "":
		return refuse(server.CodeNotConfigured, "the OONI program is not ready")
	}
	if a.d.Audit != nil {
		a.d.Audit(auditRun, groups)
	}
	a.d.Started(resp.RunID)
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": resp.RunID}}
}

// Result is one run with its breakdown; Error: its reports could not be read.
type Result struct {
	ooni.Run
	Summary *ooni.Summary `json:"summary,omitempty"`
	Error   bool          `json:"error,omitempty"`
}

func (a *Area) serveResults(*server.Request) server.Answer {
	runs, err := a.d.Reports.Runs(resultsMax)
	if err != nil {
		runs = nil // no folder yet: no run
	}
	out := make([]Result, 0, len(runs))
	for _, run := range runs {
		res := Result{Run: run}
		if s, ok := a.summary(run); ok {
			res.Summary = &s
		} else {
			res.Error = true
		}
		out = append(out, res)
	}
	return server.Answer{Body: map[string]any{"runs": out}}
}

func (a *Area) summary(run ooni.Run) (ooni.Summary, bool) {
	a.mu.Lock()
	s, ok := a.cache[run.ID]
	a.mu.Unlock()
	if ok {
		return s, true
	}
	ms, err := a.measurements(context.Background(), run)
	if err != nil {
		return ooni.Summary{}, false
	}
	s = ooni.Summarize(ms)
	a.mu.Lock()
	if len(a.cache) >= cacheMax {
		clear(a.cache)
	}
	a.cache[run.ID] = s
	a.mu.Unlock()
	return s, true
}

// measurements are the run's stored rows; a run not stored yet is read from its reports once
// and stored (the store refuses a run past its 90 days).
func (a *Area) measurements(ctx context.Context, run ooni.Run) ([]ooni.Measurement, error) {
	if a.d.Stored != nil {
		if ms, ok, err := a.d.Stored.Measurements(ctx, run.ID); err == nil && ok {
			return ms, nil
		}
	}
	ms, err := a.d.Reports.Measurements(run)
	if err == nil && a.d.Stored != nil {
		_ = a.d.Stored.Fill(ctx, run, ms) // not stored: read again next time
	}
	return ms, err
}

func (a *Area) serveMeasurement(r *server.Request) server.Answer {
	id := r.Query.Str("run")
	runs, _ := a.d.Reports.Runs(resultsMax * 10)
	for _, run := range runs {
		if run.ID != id {
			continue
		}
		ms, err := a.measurements(context.Background(), run)
		if err != nil {
			return refuse(server.CodeUnavailable, "the run's reports cannot be read")
		}
		if ms == nil {
			ms = []ooni.Measurement{}
		}
		return server.Answer{Body: map[string]any{"run": run, "summary": ooni.Summarize(ms), "measurements": ms}}
	}
	return refuse(server.CodeNotFound, "no such run")
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}
