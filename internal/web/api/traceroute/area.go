//go:build !router

// Package traceroute is the traceroute area of the general build's web API (package G3a; Python
// /api/traceroute/run, /stop, /status): the owner starts one trace at a time as a job of kind
// trace, stops it, and reads the newest one with its hops. internal/trace does the work; this
// area only parses and formats.
package traceroute

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"nmb/internal/trace"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteRun    = "trace.run"
	RouteStop   = "trace.stop"
	RouteStatus = "trace.status"
	base        = "/api/traceroute"
	jobKind     = "trace"
	jobPrefix   = jobKind + "-"
	maxBody     = 1024
)

// Service is what the area drives (*trace.Service).
type Service interface {
	Start(trace.Request) (trace.Snapshot, error)
	Stop() (trace.Snapshot, error)
	Latest() (trace.Snapshot, bool)
	Get(id int64) (trace.Snapshot, bool)
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Area is the traceroute area; it is also the server.Jobs of kind trace.
type Area struct{ svc Service }

// New makes the area.
func New(svc Service) (*Area, error) {
	if svc == nil {
		return nil, errors.New("trace area: a service is needed")
	}
	return &Area{svc: svc}, nil
}

func runFields() []server.Field {
	return []server.Field{
		{Name: "target", Alias: "host", Kind: server.KindStr, Required: true, Min: 1, Max: 253},
		{Name: "method", Kind: server.KindEnum, Enum: []string{trace.MethodICMP, trace.MethodUDP}},
		{Name: "max_hops", Kind: server.KindInt, Min: trace.MinHops, Max: trace.MaxHops},
		{Name: "ip_version", Kind: server.KindEnum, Enum: []string{trace.FamilyAuto, trace.FamilyV4, trace.FamilyV6}},
	}
}

// Register adds the routes: all owner only.
func (a *Area) Register(r Registrar) error {
	for _, rt := range []server.Route{
		{ID: RouteRun, Method: http.MethodPost, Pattern: base + "/run", Role: server.RoleOwner, Rate: server.RateAction,
			Body: runFields(), MaxBody: maxBody, Handler: a.run},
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

// requestOf is the body as a trace request, with Python's defaults (ICMP, 30 hops, auto).
func requestOf(b server.Values) trace.Request {
	r := trace.Request{Target: b.Str("target"), Method: trace.MethodICMP, MaxHops: trace.DefaultHops, Family: trace.FamilyAuto}
	if b.Has("method") {
		r.Method = b.Str("method")
	}
	if b.Has("max_hops") {
		r.MaxHops = int(b.Int("max_hops"))
	}
	if b.Has("ip_version") {
		r.Family = b.Str("ip_version")
	}
	return r
}

func (a *Area) run(r *server.Request) server.Answer {
	v, err := a.svc.Start(requestOf(r.Body))
	switch {
	case errors.Is(err, trace.ErrBusy):
		return refuse("busy", "a traceroute is already running")
	case errors.Is(err, trace.ErrTarget):
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "not a host name or address",
			Issues: []server.Issue{{Field: "target", Code: server.CodePattern}}}}
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the traceroute cannot start"}}
	}
	return server.JobStarted(jobOf(v))
}

func (a *Area) stop(*server.Request) server.Answer {
	v, err := a.svc.Stop()
	if err != nil {
		return refuse("not_running", "no traceroute is running")
	}
	return server.Answer{Body: statusBody{Running: true, Latest: &v, Job: jobID(v.ID)}}
}

// statusBody is trace.status's answer: the newest run (null before the first) and its job id.
type statusBody struct {
	Running bool            `json:"running"`
	Job     string          `json:"job,omitempty"`
	Latest  *trace.Snapshot `json:"latest"`
}

func (a *Area) status(*server.Request) server.Answer {
	v, ok := a.svc.Latest()
	if !ok {
		return server.Answer{Body: statusBody{}}
	}
	return server.Answer{Body: statusBody{Running: v.FinishedTS == 0, Latest: &v, Job: jobID(v.ID)}}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

func jobID(id int64) string { return jobPrefix + strconv.FormatInt(id, 10) }

// Job implements server.Jobs for kind trace: the newest run only.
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

// jobOf is a run as a 4.13 job; a failed run carries its end code.
func jobOf(v trace.Snapshot) server.Job {
	started := v.StartedTS
	j := server.Job{ID: jobID(v.ID), Kind: jobKind, State: v.State, Route: RouteRun, StartedTS: &started}
	if v.FinishedTS != 0 {
		fin := v.FinishedTS
		j.FinishedTS = &fin
	}
	if v.State == trace.StateFailed {
		j.Error = &server.Error{Code: v.End, Detail: "the traceroute failed"}
	}
	return j
}
