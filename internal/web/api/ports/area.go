//go:build !router

// Package ports is the port check area of the general build's web API (package G3b; Python
// /api/portcheck): the owner starts one check at a time as a job of kind portcheck, stops it,
// and reads the newest one with its ports. The request carries no host and no port: the table
// is fixed in internal/portcheck, which does the work; this area only formats.
package ports

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"nmb/internal/portcheck"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteRun    = "portcheck.run"
	RouteStop   = "portcheck.stop"
	RouteStatus = "portcheck.status"
	base        = "/api/portcheck"
	jobKind     = "portcheck"
	jobPrefix   = jobKind + "-"
	maxBody     = 1024
)

// Service is what the area drives (*portcheck.Service).
type Service interface {
	Start() (portcheck.Snapshot, error)
	Stop() (portcheck.Snapshot, error)
	Latest() (portcheck.Snapshot, bool)
	Get(id int64) (portcheck.Snapshot, bool)
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the port check area; it is also the server.Jobs of kind portcheck.
type Area struct{ svc Service }

// New makes the area.
func New(svc Service) (*Area, error) {
	if svc == nil {
		return nil, errors.New("portcheck area: a service is needed")
	}
	return &Area{svc: svc}, nil
}

// Register adds the routes: all owner only.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteRun, Method: http.MethodPost, Pattern: base + "/run", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxBody, Handler: a.run},
		{ID: RouteStop, Method: http.MethodPost, Pattern: base + "/stop", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxBody, Handler: a.stop},
		{ID: RouteStatus, Method: http.MethodGet, Pattern: base + "/status", Role: server.RoleOwner, Rate: server.RateRead,
			Handler: a.status},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

func (a *Area) run(*server.Request) server.Answer {
	v, err := a.svc.Start()
	switch {
	case errors.Is(err, portcheck.ErrBusy):
		return refuse("busy", "a port check is already running")
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the port check cannot start"}}
	}
	return server.JobStarted(jobOf(v))
}

func (a *Area) stop(*server.Request) server.Answer {
	v, err := a.svc.Stop()
	if err != nil {
		return refuse("not_running", "no port check is running")
	}
	return server.Answer{Body: statusBody{Running: true, Latest: &v, Job: jobID(v.ID)}}
}

// statusBody is portcheck.status's answer: the newest run (null before the first), its job id,
// and the fixed table so that the page can name the ports still to come.
type statusBody struct {
	Running bool                `json:"running"`
	Job     string              `json:"job,omitempty"`
	Latest  *portcheck.Snapshot `json:"latest"`
	Table   []portcheck.Target  `json:"table,omitempty"`
}

func (a *Area) status(*server.Request) server.Answer {
	v, ok := a.svc.Latest()
	if !ok {
		return server.Answer{Body: statusBody{Table: portcheck.Targets()}}
	}
	return server.Answer{Body: statusBody{Running: v.FinishedTS == 0, Latest: &v, Job: jobID(v.ID), Table: portcheck.Targets()}}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func jobID(id int64) string { return jobPrefix + strconv.FormatInt(id, 10) }

// Job implements server.Jobs for kind portcheck: the newest run only.
func (a *Area) Job(id string) (server.Job, bool) {
	num, ok := strings.CutPrefix(id, jobPrefix)
	if !ok || !server.ValidJobID(id) {
		return server.Job{}, false
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil {
		return server.Job{}, false
	}
	v, ok := a.svc.Get(n)
	if !ok {
		return server.Job{}, false
	}
	return jobOf(v), true
}

// jobOf is a run as a 4.13 job.
func jobOf(v portcheck.Snapshot) server.Job {
	started := v.StartedTS
	j := server.Job{ID: jobID(v.ID), Kind: jobKind, State: v.State, Route: RouteRun, StartedTS: &started}
	if v.FinishedTS != 0 {
		fin := v.FinishedTS
		j.FinishedTS = &fin
	}
	return j
}
