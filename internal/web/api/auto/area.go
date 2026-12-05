//go:build !router

// Package auto is the web area of the measurement automation (package AUTO; Python's
// "Measurement Automation & Server Fleet" tab, web/server.py@ad3758c schedule, speedtest config,
// iperf extra servers and scheduler_status): what the schedule runs on and when it runs next,
// the engines, Ookla's safe interval, the traffic gate and its newest sample, and the iPerf3
// servers with "test this server now". The settings themselves are set with config.set (the box
// settings file); this area reads and starts, and holds no secret.
package auto

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/cron"
	"nmb/internal/speed/ookla"
	"nmb/internal/speed/runner"
	"nmb/internal/web/lite"
	"nmb/internal/web/server"
)

// Route ids and addresses.
const (
	RouteGet  = "automation.get"
	RouteTest = "automation.test_server"
	// RouteOoklaServers is the list of Ookla's servers nearest to the box (no test).
	RouteOoklaServers = "automation.ookla_servers"
	// RouteFallback sets the Ookla fallback list and switch (OOKLA-FAILOVER).
	RouteFallback  = "automation.ookla_fallback"
	ooklaListBound = 30 * time.Second
	base           = "/api/automation"
	maxServer      = 262 // [v6]:port, or a 253-byte name and its port
	testGap        = 60 * time.Second
	jobKind        = "speed" // the speed area answers GET /api/jobs/speed-<id>
	engOokla       = "ookla"
	engAll         = "all"
)

// Runner is the part of the runner the area uses (*runner.Runner).
type Runner interface {
	Status() runner.Status
	SubmitIperfServer(o budget.Origin, hostport string) (int64, bool, error)
}

// Deps are the area's parts, all passed in.
type Deps struct {
	Clock    clock.Clock
	Runner   Runner
	Settings func() speedconf.Settings
	Auto     func() runner.Auto
	// OoklaServers is nmb-ookla.service's server list (ooklasvc.ServerList): the list, or a
	// refusal code (rate_limited, busy), or an error; nil: no Ookla on this box.
	OoklaServers func(ctx context.Context) ([]ookla.ServerInfo, string, error)
	// Failover is the Ookla server failover (OOKLA-FAILOVER); nil: none.
	Failover Failover
	// Audit gets one line per accepted change (event and member names, never a value); nil: none.
	Audit func(event string, names []string)
}

// Failover is the daemon's Ookla failover state (fulld): the owner's list and switch, the health
// of each remembered id, and the chosen id that seems gone (0: none).
type Failover interface {
	Fallback() (ids []uint32, auto bool)
	SetFallback(ids []uint32, auto bool) error
	Health() []Health
	Gone() uint32
}

// Health is one id's record as served.
type Health struct {
	ID         uint32 `json:"id"`
	State      string `json:"state"` // ok, failing, unknown
	LastOKMs   int64  `json:"last_ok_ms,omitempty"`
	LastFailMs int64  `json:"last_fail_ms,omitempty"`
	Fails      int    `json:"fails"`
}

// Area is the automation area.
type Area struct {
	d    Deps
	mu   sync.Mutex
	last clock.Mono // the newest test start; zero: none
}

// New checks the parts and makes the area.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.Runner == nil || d.Settings == nil || d.Auto == nil {
		return nil, errors.New("web/api/auto: missing dependency")
	}
	return &Area{d: d}, nil
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	body := []server.Field{{Name: "server", Kind: server.KindStr, Required: true, Min: 3, Max: maxServer, Check: hostPortOK}}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteTest, Method: http.MethodPost, Pattern: base + "/test_server", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: 512, Body: body, Handler: a.serveTest},
		{ID: RouteOoklaServers, Method: http.MethodGet, Pattern: base + "/ookla_servers", Role: server.RoleOwner, Rate: server.RateAction,
			Handler: a.serveOoklaServers},
		{ID: RouteFallback, Method: http.MethodPost, Pattern: base + "/ookla_fallback", Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: 1024, Body: []server.Field{
				{Name: "ids", Kind: server.KindStrList, Min: 1, Max: 10, MaxItems: ookla.MaxFallback},
				{Name: "auto", Kind: server.KindBool, Required: true},
				{Name: "current_password", Kind: server.KindStr, Required: true, Min: 1, Max: 128},
			}, Handler: a.serveFallback},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// hostPortOK is host:port with a port 1-65535: an IP literal ([v6] in brackets) or a host name
// of letters, digits, hyphens and dots. The runner then takes only a configured server.
func hostPortOK(s string) bool {
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Port() != 0 && ap.Addr().Zone() == ""
	}
	h, p, err := net.SplitHostPort(s)
	if err != nil || h == "" || len(h) > 253 {
		return false
	}
	if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
		return false
	}
	return hostChars(h)
}

// hostChars is true when h holds only letters, digits, hyphens and dots.
func hostChars(h string) bool {
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func (a *Area) serveGet(*server.Request) server.Answer {
	conf, auto, st := a.d.Settings(), a.d.Auto(), a.d.Runner.Status()
	v := viewOf(conf, auto, st, a.d.Clock.Wall())
	if a.d.Failover != nil {
		ids, on := a.d.Failover.Fallback()
		v.Failover = &failoverView{IDs: ids, Auto: on, Health: a.d.Failover.Health(), Gone: a.d.Failover.Gone()}
	}
	return server.Answer{Body: v}
}

// serveTest is "test this server now": one run of one configured iPerf3 server, at most one a
// minute from this page; the job is a speed job.
func (a *Area) serveTest(r *server.Request) server.Answer {
	hp := r.Body.Str("server")
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.d.Clock.Mono()
	if !a.last.IsZero() && now.Sub(a.last) < testGap {
		secs := int64((testGap - now.Sub(a.last) + time.Second - 1) / time.Second)
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "one server test a minute", RetryAfterS: max(secs, 1)}}
	}
	id, waits, err := a.d.Runner.SubmitIperfServer(budget.OriginWeb, hp)
	switch {
	case errors.Is(err, runner.ErrServerNotListed):
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "not a configured iPerf3 server",
			Issues: []server.Issue{{Field: "server", Code: "not_listed", Key: "api.error.automation.not_listed"}}}}
	case err != nil:
		return server.Answer{Err: &server.Error{Code: "busy", Detail: "the runner takes no test now"}}
	}
	a.last = now
	state := server.JobRunning
	if waits {
		state = server.JobQueued
	}
	return server.JobStarted(server.Job{ID: jobKind + "-" + strconv.FormatInt(id, 10), Kind: jobKind, State: state, Route: RouteTest})
}

// The answer of automation.get.
type (
	view struct {
		Schedule scheduleView  `json:"schedule"`
		Engines  enginesView   `json:"engines"`
		Ookla    ooklaView     `json:"ookla"`
		Gate     gateView      `json:"gate"`
		Servers  []string      `json:"iperf3_servers"`
		Failover *failoverView `json:"ookla_failover,omitempty"`
	}
	scheduleView struct {
		Mode      string `json:"mode"` // speedtest.schedule_mode
		Kind      string `json:"kind"` // cron or interval
		Cron      string `json:"cron,omitempty"`
		State     string `json:"state"`
		NextRunTS *int64 `json:"next_run_ts"` // null: not known
		IntervalS int64  `json:"interval_s,omitempty"`
		Missed    uint64 `json:"missed_ticks"`
	}
	enginesView struct {
		Automated string   `json:"automated"`
		Mixed     []string `json:"mixed"`
		Set       []string `json:"set"`
	}
	ooklaView struct {
		SafeMin int64  `json:"safe_min"`
		Used    bool   `json:"used"`
		GapMin  *int64 `json:"gap_min"` // the schedule's shortest gap; null: not known
		Warn    bool   `json:"warn"`
	}
	gateView struct {
		Mode             string    `json:"mode"`
		Percent          float64   `json:"threshold_percent"`
		Kbps             int64     `json:"threshold_kbps"`
		ContractDownMbps *float64  `json:"contract_down_mbps"`
		EffectiveKbps    int64     `json:"effective_kbps"`
		Basis            string    `json:"basis"`
		Last             *gateLast `json:"last"`
		GatedTotal       uint64    `json:"gated_total"`
		// State is the gate now: off, unknown (no sample yet or counters unreadable), waiting
		// (a scheduled job samples the link), idle or busy (LOGFIX 6).
		State      string `json:"state"`
		LastSkipTS *int64 `json:"last_skip_ts"` // the newest skipped job; null: none
	}
	gateLast struct {
		TS       int64  `json:"ts"`
		RateKbps *int64 `json:"rate_kbps"` // null: the counters could not be read
		Gated    bool   `json:"gated"`
		Link     string `json:"link,omitempty"`
	}
)

func viewOf(conf speedconf.Settings, auto runner.Auto, st runner.Status, wall time.Time) view {
	v := view{Schedule: scheduleView{Mode: string(conf.Speedtest.ScheduleMode), Kind: "interval", State: st.Sched.State,
		IntervalS: st.IntervalS, Missed: st.CronMissed},
		Engines: enginesView{Automated: string(conf.Speedtest.AutomatedEngine), Mixed: nonNil(conf.Speedtest.MixedEngines), Set: nonNil(st.Engines)},
		Servers: servers(conf.Iperf)}
	if auto.Cron != "" {
		v.Schedule.Kind, v.Schedule.Cron = "cron", auto.Cron
	}
	if st.NextRunTS > 0 {
		v.Schedule.NextRunTS = &st.NextRunTS
	}
	v.Ookla = ooklaOf(conf.Speedtest, auto, st, wall)
	v.Gate = gateOf(auto.Gate, st.Gate)
	return v
}

// ooklaOf: Ookla is used when it is the automated engine or a mixed run's engine; the warning
// is shown when the schedule's shortest gap is under the safe interval (the runner then skips
// Ookla at the ticks between, never runs it more often).
func ooklaOf(sp speedconf.Speedtest, auto runner.Auto, st runner.Status, wall time.Time) ooklaView {
	o := ooklaView{SafeMin: runner.OoklaSafeMin}
	o.Used = string(sp.AutomatedEngine) == engOokla || string(sp.AutomatedEngine) == engAll && slices.Contains(sp.MixedEngines, engOokla)
	if spec, err := cron.Parse(auto.Cron); auto.Cron != "" && err == nil {
		if gap, ok := spec.ShortestGap(wall, wall.Location()); ok {
			m := int64(gap / time.Minute)
			o.GapMin = &m
		}
	} else if auto.Cron == "" && st.IntervalS > 0 {
		m := st.IntervalS / 60
		o.GapMin = &m
	}
	o.Warn = o.Used && sp.ScheduleMode == "scheduled" && o.GapMin != nil && *o.GapMin < runner.OoklaSafeMin
	return o
}

func gateOf(g runner.Gate, s runner.GateStatus) gateView {
	v := gateView{Mode: g.Mode, Percent: g.Percent, Kbps: g.Kbps, GatedTotal: s.GatedTotal}
	if g.ContractDownMbps > 0 {
		c := g.ContractDownMbps
		v.ContractDownMbps = &c
	}
	var on bool
	v.EffectiveKbps, v.Basis, on = g.Threshold()
	v.State = gateStateOf(on, s)
	if s.LastGatedTS > 0 {
		ts := s.LastGatedTS
		v.LastSkipTS = &ts
	}
	if s.Known && s.State != runner.GateStateWaiting {
		v.Last = &gateLast{TS: s.TS, Gated: s.Gated, Link: s.Link}
		if !s.Unreadable {
			rate := s.RateKbps
			v.Last.RateKbps = &rate
		}
	}
	return v
}

// gateStateOf is the gate's state for the page: off when no mode is set, unknown before the
// first sample.
func gateStateOf(on bool, s runner.GateStatus) string {
	switch {
	case !on:
		return "off"
	case !s.Known || s.State == "":
		return runner.GateStateUnknown
	}
	return s.State
}

// servers are the configured iPerf3 servers as host:port: target_host:target_port, then
// extra_servers (the fleet).
func servers(c speedconf.Iperf) []string {
	out := []string{}
	if c.TargetHost != "" && c.TargetPort > 0 {
		out = append(out, net.JoinHostPort(c.TargetHost, strconv.FormatInt(c.TargetPort, 10)))
	}
	for _, s := range c.ExtraServers {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// serveOoklaServers is the program's server list through nmb-ookla.service: nearest first; the
// service keeps it an hour and runs the program for it at most once a minute (rate_limited).
func (a *Area) serveOoklaServers(r *server.Request) server.Answer {
	if a.d.OoklaServers == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "no Ookla on this box"}}
	}
	ctx, cancel := a.d.Clock.WithTimeout(r.Ctx, ooklaListBound)
	defer cancel()
	list, refused, err := a.d.OoklaServers(ctx)
	switch {
	case refused == "rate_limited":
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "one server list a minute", RetryAfterS: 60}}
	case refused != "":
		return server.Answer{Err: &server.Error{Code: "busy", Detail: "an Ookla test runs"}}
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the Ookla service gave no server list"}}
	}
	if list == nil {
		list = []ookla.ServerInfo{}
	}
	body := map[string]any{"servers": list, "distance_given": distanceGiven(list)}
	if a.d.Failover != nil {
		body["health"] = a.d.Failover.Health()
	}
	return server.Answer{Body: body}
}

func distanceGiven(list []ookla.ServerInfo) bool {
	for _, s := range list {
		if s.Distance != nil {
			return true
		}
	}
	return false
}

// failoverView is GET /api/automation's ookla_failover member.
type failoverView struct {
	IDs    []uint32 `json:"ids"`
	Auto   bool     `json:"auto"`
	Health []Health `json:"health"`
	Gone   uint32   `json:"gone"` // the chosen id that failed in 3 runs in a row; 0: none
}

// serveFallback is automation.ookla_fallback: the ids (numbers 1..2^31-1, at most 5, none twice)
// and the switch, with the session's password checked again; one audit line with member names.
func (a *Area) serveFallback(r *server.Request) server.Answer {
	pw := []byte(r.Body.Str("current_password"))
	defer clear(pw)
	if a.d.Failover == nil {
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "no Ookla on this box"}}
	}
	var ids []uint32
	for _, t := range r.Body.List("ids") {
		n, err := strconv.ParseUint(t, 10, 32)
		if err != nil || n < 1 || n > 1<<31-1 || strconv.FormatUint(n, 10) != t || slices.Contains(ids, uint32(n)) {
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "a server id is not valid",
				Issues: []server.Issue{{Field: "ids", Code: server.CodeInvalid, Key: "automation.error.invalid"}}}}
		}
		ids = append(ids, uint32(n))
	}
	if refusal := confirmRefusal(r.Confirm(pw)); refusal != nil {
		return server.Answer{Err: refusal}
	}
	if ids == nil {
		ids = []uint32{}
	}
	if err := a.d.Failover.SetFallback(ids, r.Body.Bool("auto")); err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the setting could not be written"}}
	}
	if a.d.Audit != nil {
		a.d.Audit("web_automation_changed", []string{RouteFallback, "ids", "auto"})
	}
	return a.serveGet(r)
}

func confirmRefusal(ans lite.LoginAnswer) *server.Error {
	switch ans.Result {
	case lite.LoginOK:
		return nil
	case lite.LoginFailed:
		return &server.Error{Code: server.CodeBadCredentials, Detail: "the current password is wrong"}
	case lite.LoginLocked:
		return &server.Error{Code: server.CodeLoginLocked, Detail: "too many failed logins", RetryAfterS: max(int64(ans.Retry/time.Second), 1)}
	case lite.LoginBusy:
		return &server.Error{Code: server.CodeRateLimited, Detail: "another password is being checked", RetryAfterS: max(int64(ans.Retry/time.Second), 1)}
	case lite.LoginNoSession:
		return &server.Error{Code: server.CodeSessionExpired, Detail: "the session has ended"}
	}
	return &server.Error{Code: server.CodeUnavailable, Detail: "the password could not be checked"}
}
