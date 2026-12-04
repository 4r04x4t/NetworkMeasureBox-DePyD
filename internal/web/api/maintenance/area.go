//go:build !router

// Package maintenance is the maintenance area of the general build's web API (package G6): the
// audit the root helper publishes (NMB services, disk, time sync, DNS, kernel tuning, drivers
// report), a new audit, the one safe fix (restart of an NMB service of the fixed list), the
// kernel tuning from the allow-list and its revert. Owner only. nmbd holds no right: it writes
// one small request file; the root helper nmb-maint-apply checks it again and acts.
package maintenance

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	m "nmb/internal/maint"
	"nmb/internal/web/server"
)

// Route ids.
const (
	RouteGet     = "system.maint.get"
	RouteAudit   = "system.maint.audit"
	RouteRestart = "system.maint.restart"
	RouteSysctl  = "system.maint.sysctl"
	RouteRevert  = "system.maint.sysctl_revert"
	base         = "/api/system/maintenance"
	auditEvent   = "web_maintenance_request"
	maxBody      = 2048
	// staleAfter: the newest audit is older than this (nmb-maint.timer audits every hour).
	staleAfter = 2 * 3600
)

// Deps are the area's outside parts.
type Deps struct {
	Status func() (m.Status, error)
	Write  func(b []byte) error // the request file (atomic)
	Random func(p []byte) error
	Now    func() time.Time
	Audit  func(event string, names []string)
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the maintenance area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Status == nil || d.Write == nil || d.Random == nil || d.Now == nil {
		return nil, errors.New("maintenance area: status, write, random and clock are needed")
	}
	return &Area{d: d}, nil
}

func sysctlItem(s string) bool {
	k, v, ok := strings.Cut(s, "=")
	return ok && m.CheckSysctl(map[string]string{k: v}) == nil
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	yes := server.Field{Name: "confirm", Kind: server.KindEnum, Enum: []string{"YES"}, Required: true}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteAudit, Method: http.MethodPost, Pattern: base + "/audit", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64, Handler: a.serveAudit},
		{ID: RouteRestart, Method: http.MethodPost, Pattern: base + "/restart", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 256,
			Body: []server.Field{{Name: "unit", Kind: server.KindEnum, Enum: m.Units(), Required: true}, yes}, Handler: a.serveRestart},
		{ID: RouteSysctl, Method: http.MethodPost, Pattern: base + "/sysctl", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body:    []server.Field{{Name: "values", Kind: server.KindStrList, Min: 3, Max: 96, MaxItems: m.MaxSysctl, Check: sysctlItem, Required: true}, yes},
			Handler: a.serveSysctl},
		{ID: RouteRevert, Method: http.MethodPost, Pattern: base + "/sysctl_revert", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 64,
			Body: []server.Field{yes}, Handler: a.serveRevert},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// View is the page's record.
type View struct {
	m.Status
	Helper   string            `json:"helper"` // ok, stale, missing
	Now      int64             `json:"now"`
	Units    []string          `json:"units"`
	Keys     []string          `json:"keys"`
	Proposed map[string]string `json:"proposed"`
}

func (a *Area) view() View {
	st, err := a.d.Status()
	v := View{Status: st, Helper: "ok", Now: a.d.Now().Unix(), Units: m.Units(), Keys: m.SysctlKeys(), Proposed: m.Measuring()}
	switch {
	case err != nil:
		v.Status, v.Helper = m.Status{}, "missing"
	case v.Now-st.Checked > staleAfter:
		v.Helper = "stale"
	}
	if v.Services == nil {
		v.Services = []m.Service{}
	}
	if v.Disks == nil {
		v.Disks = []m.Disk{}
	}
	return v
}

func (a *Area) serveGet(*server.Request) server.Answer { return server.Answer{Body: a.view()} }

func (a *Area) request(w m.Want) server.Answer {
	id := make([]byte, 8)
	if a.d.Random(id) != nil {
		return unavailable()
	}
	w.ID = hex.EncodeToString(id)
	if _, err := m.ParseWant(mustJSON(w)); err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the request is not taken"}}
	}
	if a.d.Write(mustJSON(w)) != nil {
		return unavailable()
	}
	if a.d.Audit != nil {
		a.d.Audit(auditEvent, []string{w.Action})
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": w.ID, "view": a.view()}}
}

func mustJSON(w m.Want) []byte {
	b, _ := json.Marshal(w)
	return b
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the maintenance request cannot be written"}}
}

func (a *Area) serveAudit(*server.Request) server.Answer {
	return a.request(m.Want{Action: m.ActAudit})
}

func (a *Area) serveRestart(r *server.Request) server.Answer {
	return a.request(m.Want{Action: m.ActRestart, Unit: r.Body.Str("unit")})
}

func (a *Area) serveSysctl(r *server.Request) server.Answer {
	vals := map[string]string{}
	for _, s := range r.Body.List("values") {
		k, v, _ := strings.Cut(s, "=")
		if _, dup := vals[k]; dup {
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "a key is given twice",
				Issues: []server.Issue{{Field: "values", Code: server.CodeInvalid}}}}
		}
		vals[k] = v
	}
	return a.request(m.Want{Action: m.ActSysctlApply, Sysctl: vals})
}

func (a *Area) serveRevert(*server.Request) server.Answer {
	return a.request(m.Want{Action: m.ActSysctlRevert})
}
