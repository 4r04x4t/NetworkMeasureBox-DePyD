//go:build !router

// Package sysactions is the owner's system actions of the general build's web API (package G1): a
// reboot and a restart of NMB's services (each after a confirmation and the owner's password,
// with an audit entry), and three read-only views (tasks, journal, OS package updates). nmbd
// holds no right: it writes one small request file and reads what the root helper publishes.
package sysactions

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"nmb/internal/sysact"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and fixed words.
const (
	RouteState       = "system.actions.get"
	RouteReboot      = "system.reboot"
	RouteAutoReboot  = "system.auto_reboot.set"
	RouteRestart     = "system.restart_services"
	RouteTasks       = "system.tasks.get"
	RouteTasksRun    = "system.tasks.refresh"
	RouteLog         = "system.syslog.get"
	RouteLogRun      = "system.syslog.refresh"
	RouteLogDownload = "system.syslog.download"
	RouteUpd         = "system.updates.get"
	RouteUpdRun      = "system.updates.check"
	auditReboot      = "web_system_reboot"
	auditAutoReboot  = "web_auto_reboot_config"
	auditRestart     = "web_system_restart"
	memberPW         = "current_password"
	memberConfirm    = "confirm"
	maxBody          = 512
	confirmReboot    = "reboot"
	confirmRestart   = "restart"
)

// AutoRebootView is the auto-reboot policy and last trigger time.
type AutoRebootView struct {
	Enabled       bool  `json:"enabled"`
	Hour          int   `json:"hour"`
	MinUptimeMin  int   `json:"min_uptime_min"`
	CooldownHours int   `json:"cooldown_hours"`
	LastTS        int64 `json:"last_ts,omitempty"`
}

// Deps are the area's outside parts.
type Deps struct {
	Result         func(action string) (sysact.Result, error) // the helper's published result
	Helper         func() bool                                // the helper is installed (its folder exists)
	Write          func(b []byte) error                       // the request file (atomic)
	Random         func(p []byte) error
	Now            func() time.Time
	Audit          func(event string, names []string)
	RebootRequired func() bool
	AutoReboot     func() AutoRebootView
	SetAutoReboot  func(enabled bool, hour int) error
}

// Registrar is where the area puts its routes.
type Registrar interface{ Register(server.Route) error }

// Area is the system actions.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Result == nil || d.Helper == nil || d.Write == nil || d.Random == nil || d.Now == nil || d.Audit == nil {
		return nil, errors.New("system actions area: result, helper, write, random, clock and audit are needed")
	}
	return &Area{d: d}, nil
}

func pw() server.Field {
	return server.Field{Name: memberPW, Kind: server.KindStr, Required: true, Min: 1, Max: 128}
}

// Register adds the routes. Every route is the owner's.
func (a *Area) Register(r Registrar) error {
	own, rd, act := server.RoleOwner, server.RateRead, server.RateAction
	get := func(id, p string, h server.Handler, q ...server.Field) server.Route {
		return server.Route{ID: id, Method: http.MethodGet, Pattern: p, Role: own, Rate: rd, Query: q, Handler: h}
	}
	post := func(id, p string, h server.Handler, b ...server.Field) server.Route {
		return server.Route{ID: id, Method: http.MethodPost, Pattern: p, Role: own, Rate: act, MaxBody: maxBody, Body: b, Handler: h}
	}
	logUnits := append([]string{sysact.JournalSystem}, sysact.Units...)
	routes := []server.Route{
		get(RouteState, "/api/system/actions", a.serveState),
		post(RouteReboot, "/api/system/reboot", a.serveReboot,
			server.Field{Name: memberConfirm, Kind: server.KindEnum, Required: true, Enum: []string{confirmReboot}}, pw()),
		post(RouteRestart, "/api/system/restart-services", a.serveRestart,
			server.Field{Name: "unit", Kind: server.KindEnum, Required: true, Enum: append([]string{sysact.UnitAll}, sysact.Units...)},
			server.Field{Name: memberConfirm, Kind: server.KindEnum, Required: true, Enum: []string{confirmRestart}}, pw()),
		get(RouteTasks, "/api/system/tasks", a.serveResult(sysact.ActTasks)),
		post(RouteTasksRun, "/api/system/tasks", a.serveAsk(sysact.ActTasks)),
		get(RouteLog, "/api/system/syslog", a.serveResult(sysact.ActJournal)),
		{ID: RouteLogDownload, Method: http.MethodGet, Pattern: "/api/system/syslog/download", Role: own, Rate: act, Handler: a.serveLogDownload},
		post(RouteLogRun, "/api/system/syslog", a.serveAsk(sysact.ActJournal),
			server.Field{Name: "unit", Kind: server.KindEnum, Required: true, Enum: logUnits},
			server.Field{Name: "lines", Kind: server.KindInt, Min: sysact.LinesMin, Max: sysact.LinesMax}),
		get(RouteUpd, "/api/system/updates", a.serveResult(sysact.ActUpdates)),
		post(RouteUpdRun, "/api/system/updates/check", a.serveAsk(sysact.ActUpdates)),
	}
	if a.d.SetAutoReboot != nil {
		routes = append(routes, post(RouteAutoReboot, "/api/system/auto-reboot", a.serveAutoReboot,
			server.Field{Name: "enabled", Kind: server.KindBool, Required: true},
			server.Field{Name: "hour", Kind: server.KindInt, Required: true, Min: 0, Max: 23}, pw()))
	}
	for _, rt := range routes {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// StateView is the actions page's record.
type StateView struct {
	Helper         string          `json:"helper"` // ok, missing
	Units          []string        `json:"units"`
	Reboot         *sysact.Result  `json:"reboot,omitempty"`
	Restart        *sysact.Result  `json:"restart,omitempty"`
	RebootRequired bool            `json:"reboot_required"`
	AutoReboot     *AutoRebootView `json:"auto_reboot,omitempty"`
	Now            int64           `json:"now"`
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
	v := StateView{Helper: a.helper(), Units: append([]string(nil), sysact.Units...), Now: a.d.Now().Unix()}
	v.Reboot, v.Restart = a.last(sysact.ActReboot), a.last(sysact.ActRestart)
	if a.d.RebootRequired != nil {
		v.RebootRequired = a.d.RebootRequired()
	}
	if a.d.AutoReboot != nil {
		ar := a.d.AutoReboot()
		v.AutoReboot = &ar
	}
	return server.Answer{Body: v}
}

// ResultView is a read-only view's record: the last result, if there is one.
type ResultView struct {
	Helper string         `json:"helper"`
	Result *sysact.Result `json:"result,omitempty"`
	Now    int64          `json:"now"`
}

func (a *Area) serveResult(action string) server.Handler {
	return func(*server.Request) server.Answer {
		return server.Answer{Body: ResultView{Helper: a.helper(), Result: a.last(action), Now: a.d.Now().Unix()}}
	}
}

func formatJournalLine(l sysact.Line) string {
	ts := time.UnixMicro(l.TimeUS).UTC().Format(time.RFC3339)
	msg := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, l.Message)
	if l.Unit != "" {
		return fmt.Sprintf("%s [%s] <%d> %s\n", ts, l.Unit, l.Priority, msg)
	}
	return fmt.Sprintf("%s <%d> %s\n", ts, l.Priority, msg)
}

func (a *Area) serveLogDownload(*server.Request) server.Answer {
	res := a.last(sysact.ActJournal)
	if res == nil {
		return refuse(server.CodeNotFound, "no syslog snapshot available; refresh first")
	}
	var buf bytes.Buffer
	for _, l := range res.Journal {
		buf.WriteString(formatJournalLine(l))
	}
	return server.Answer{Body: server.Document{
		Type:     server.DocText,
		Inline:   false,
		FileName: "nmb-syslog.txt",
		Bytes:    buf.Bytes(),
	}}
}

func refuse(code, detail string) server.Answer {
	return server.Answer{Err: &server.Error{Code: code, Detail: detail}}
}

// ask writes the request; the answer names its id for the page to wait on.
func (a *Area) ask(w sysact.Want) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	id, err := a.newID()
	if err != nil {
		return refuse(server.CodeInternal, "no random")
	}
	w.ID, w.At = id, a.d.Now().Unix()
	b, _ := json.Marshal(w)
	if _, err := sysact.ParseWant(b); err != nil { // the helper's own rule, checked before writing
		return refuse(server.CodeInvalid, "request refused")
	}
	if err := a.d.Write(b); err != nil {
		return refuse(server.CodeUnavailable, "the request could not be written")
	}
	return server.Answer{Status: http.StatusAccepted, Body: map[string]any{"id": id}}
}

func (a *Area) serveAsk(action string) server.Handler {
	return func(r *server.Request) server.Answer {
		w := sysact.Want{Action: action}
		if action == sysact.ActJournal {
			w.Unit, w.Lines = r.Body.Str("unit"), int(r.Body.Int("lines"))
		}
		return a.ask(w)
	}
}

func (a *Area) serveReboot(r *server.Request) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	ans := a.ask(sysact.Want{Action: sysact.ActReboot})
	if ans.Err == nil {
		a.d.Audit(auditReboot, nil)
	}
	return ans
}

func (a *Area) serveAutoReboot(r *server.Request) server.Answer {
	if a.d.SetAutoReboot == nil {
		return refuse(server.CodeUnavailable, "auto-reboot config not available")
	}
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	enabled := r.Body.Bool("enabled")
	hour := int(r.Body.Int("hour"))
	if err := a.d.SetAutoReboot(enabled, hour); err != nil {
		return refuse(server.CodeInvalid, err.Error())
	}
	a.d.Audit(auditAutoReboot, []string{fmt.Sprintf("%t@%d", enabled, hour)})
	return a.serveState(r)
}

func (a *Area) serveRestart(r *server.Request) server.Answer {
	if !a.d.Helper() {
		return refuse(server.CodeUnavailable, "the root helper is not installed")
	}
	unit := r.Body.Str("unit")
	if e := loginRefusal(r.Confirm([]byte(r.Body.Str(memberPW)))); e != nil {
		return server.Answer{Err: e}
	}
	ans := a.ask(sysact.Want{Action: sysact.ActRestart, Unit: unit})
	if ans.Err == nil {
		a.d.Audit(auditRestart, []string{unit})
	}
	return ans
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
