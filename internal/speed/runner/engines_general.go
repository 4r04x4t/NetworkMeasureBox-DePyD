//go:build !router

package runner

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/general"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
)

// The general build's engine set (package M-04c, brief M-04c R1-R3, R6, R7, R9, section 11):
// Options.Engine is iPerf3 (its servers in turn, as on the router), GeneralOptions.Engines are
// the HTTP engines, each made per job from the settings read for it. One job runs the engines
// of its plan (internal/speed/general.Plan) in run order under the one lock.

// engineAll is the run of every engine.
const engineAll = "all"

// ErrEngineMissing is SubmitEngine's refusal of an engine that is not in this build's set.
var ErrEngineMissing = errors.New("runner: the engine is not on this build")

// EngineMaker is one engine of the set beside iPerf3.
type EngineMaker struct {
	Code    string // the engine code (F-04b): the row's engine
	Version string // the row's engine_version
	// Make makes the engine from a read of the settings (once per job); an error writes the
	// engine's engine_config row (R14).
	Make func(speedconf.Settings) (speed.Engine, error)
	// Bounds are the engine's deadline and budget overshoot with these settings (D9).
	Bounds func(speedconf.Settings) (deadline time.Duration, overshoot uint64)
	// MinInterval, when set, is the least time between two attempts of a run a person did not
	// start (Ookla's hourly rule); nil or 0 = none.
	MinInterval func(speedconf.Settings) time.Duration
}

// LookupFunc looks a name up for one family ("ip4" or "ip6"; netx.Resolver.Lookup).
type LookupFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// GeneralOptions are the general build's options. Engines nil is the single-engine runner of
// the router (M-04a, M-04b), which the shared tests drive on both builds.
type GeneralOptions struct {
	Engines []EngineMaker
	// Missing are the codes of engines that could not be made at the start: logged once each.
	Missing []string
	// Lookup resolves the HTTP engines' server names (the orchestrator's decision: iPerf3's
	// names stay with Options.Resolve).
	Lookup LookupFunc
	// Pauses keeps the engines' attempts and refusal pauses across restarts; nil = memory only.
	Pauses PauseStore
	// Auto reads the automation settings (cron, traffic gate; package AUTO); nil: none.
	Auto func() Auto
	// OoklaGone is the chosen Ookla server id that failed on its side in 3 runs in a row, 0:
	// none (OOKLA-FAILOVER: the dashboard's note and the bot's alert); nil: none.
	OoklaGone func() uint32
	// Uplink is the measuring uplink of a run (package G5c); nil: the default route's link, unbound.
	Uplink func() (Uplink, error)
	// PinDial is the dialer bound to an uplink; nil with Uplink set: the runs are not made.
	PinDial func(link string) speed.DialFunc
	// Best is the iPerf3 schedule's best public server (package MISCGAPS a); nil: none.
	Best BestServer
	// WAN reads the gateway's WAN byte counters, rx+tx (UPnP; package GAPS-4); false: not
	// readable. nil: none.
	WAN func(ctx context.Context) (uint64, bool)
}

// BestServer is the "best server" option of the iPerf3 schedule: whether the owner turned it
// on, and the lowest-latency public server found by a probe now.
type BestServer interface {
	On() bool
	Pick(ctx context.Context) (host string, port uint16, ok bool)
}

// bestOn: the option is wired and on.
func (r *Runner) bestOn() bool { return r.o.Best != nil && r.o.Best.On() }

// GeneralStatus are the general build's status members (R9).
type GeneralStatus struct {
	Engines    []string // the set in run order
	LastEngine string   // the engine of the newest row; "" before one
	// Cron is the cron expression the schedule runs on; "": the engines' intervals (package AUTO).
	Cron         string
	CronMissed   uint64     // ticks dropped as missed by more than the grace
	Gate         GateStatus // the traffic gate's newest sample
	OoklaSafeMin int64      // the least minutes between two scheduled Ookla runs
	OoklaGone    uint32     // the chosen Ookla server that seems gone; 0: none
}

// generalState is the general build's part of the runner; r.mu guards it.
type generalState struct {
	missingDone bool
	seeded      bool
	lastRun     map[string]int64 // code -> newest COALESCE(cycle_ts, ts) of a row that is not skipped
	lastEngine  string
	heldCode    string // the engine of a held start's row: the first plannable engine
	configNotes map[string]clock.Mono
	pauses      map[string]PauseRecord
	cron        cronState
	heavy       heavyGate // another heavy job (OONI, heavy_general.go)
	gate        GateStatus
	restarted   bool   // restartFirst has looked at the store's newest run (SCHEDFIX)
	rotate      uint64 // the scheduled iPerf3 runs' first server (the fleet's rotation)
	// bound is the uplink of the run in progress (package G5c); only the job's goroutine uses it.
	bound boundRun
}

// jobGeneral is a job's engine: the one asked ("" = automated_engine), the code of its
// job-wide rows and the engine running now.
type jobGeneral struct {
	asked, label, current string
	// server is the one iPerf3 server of a person's "test this server" run (SubmitIperfServer);
	// zero: the configured servers.
	server server
}

// hasEngine: the runner needs iPerf3 or an engine of the set, every code given once.
func (o *Options) hasEngine() bool {
	if o.Engines == nil {
		return o.Engine != nil
	}
	seen := map[string]bool{}
	if o.Engine != nil {
		seen[engineCode] = true
	}
	for _, m := range o.Engines {
		if m.Code == "" || m.Make == nil || m.Bounds == nil || seen[m.Code] {
			return false
		}
		seen[m.Code] = true
	}
	return len(seen) > 0
}

// multi: the runner holds an engine set.
func (r *Runner) multi() bool { return r.o.Engines != nil }

// Engines is the set's codes in run order (R6).
func (r *Runner) Engines() []string {
	var have []string
	if r.o.Engine != nil {
		have = append(have, engineCode)
	}
	for _, m := range r.o.Engines {
		have = append(have, m.Code)
	}
	var st speedconf.Speedtest
	return general.Plan(st, speed.TriggerPerson, "all", have, nil, 0)
}

// maker is the set's engine of code.
func (r *Runner) maker(code string) (EngineMaker, bool) {
	for _, m := range r.o.Engines {
		if m.Code == code {
			return m, true
		}
	}
	return EngineMaker{}, false
}

// haveFor are the engines a plan may take: iPerf3 only with a server (for the schedule also the
// best public server, when that option is on), and for the schedule only while [iperf]
// automated_enabled is on (owner decision Q1).
func (r *Runner) haveFor(conf *speedconf.Settings, o budget.Origin) []string {
	return slices.DeleteFunc(r.Engines(), func(c string) bool {
		if c != engineCode {
			return false
		}
		if o == budget.OriginScheduled {
			return !conf.Iperf.AutomatedEnabled || len(serversOf(conf.Iperf)) == 0 && !r.bestOn()
		}
		return len(serversOf(conf.Iperf)) == 0
	})
}

// planFor is a job's engines in run order (R2, R6): the schedule's with mixed_engines and the
// engines' own intervals, a person's without either.
func (r *Runner) planFor(conf *speedconf.Settings, o budget.Origin, asked string) []string {
	have := r.haveFor(conf, o)
	if o != budget.OriginScheduled {
		return general.Plan(conf.Speedtest, speed.TriggerPerson, asked, have, nil, 0)
	}
	r.seedLast()
	st := cronPlan(conf.Speedtest, r.cronOn())
	return general.Plan(st, speed.TriggerScheduled, "", have, r.lastOf, r.o.Clock.Wall().UnixMilli())
}

// generalConfig is the general build's schedule (B1): the cycle of the plannable engines.
func (r *Runner) generalConfig(c *sched.Config, conf *speedconf.Settings) {
	r.restartFirst()
	if !r.multi() {
		return
	}
	r.noteMissing()
	plannable := general.Plan(conf.Speedtest, speed.TriggerScheduled, "", r.haveFor(conf, budget.OriginScheduled), nil, 0)
	*c = sched.ConfigOfGeneral(*conf, plannable)
	r.mu.Lock()
	r.gen.heldCode = ""
	if len(plannable) > 0 {
		r.gen.heldCode = plannable[0]
	}
	r.mu.Unlock()
}

// noteMissing logs each engine that could not be made, once per daemon run (R1).
func (r *Runner) noteMissing() {
	r.mu.Lock()
	done := r.gen.missingDone
	r.gen.missingDone = true
	r.mu.Unlock()
	if done {
		return
	}
	for _, c := range r.o.Missing {
		r.logq.add(logLine{level: levelWarn, event: "speed_engine_missing", values: []kv{{"engine", c}}})
	}
}

// emptyPlan: when no engine is due, the cycle passes with no job and no row (R2; Python
// runner.py 1224-1231); the next cycle counts from now.
func (r *Runner) emptyPlan(conf *speedconf.Settings) bool {
	if !r.multi() || len(r.planFor(conf, budget.OriginScheduled, "")) > 0 {
		return false
	}
	r.rebase(r.o.Clock.Mono())
	r.mu.Lock()
	r.sched.dueKnown = false
	r.mu.Unlock()
	return true
}

// submitSet is SubmitFrom on the general build: the automated engine.
func (r *Runner) submitSet(o budget.Origin) (int64, bool, error) { return r.SubmitEngine(o, "") }

// SubmitEngine is a person's run of one engine (R6): "" is automated_engine read now, "all"
// every engine of the set (no mixed_engines, no interval). An engine not in the set is
// ErrEngineMissing; a plan without an engine (iPerf3 without a server) ErrNotConfigured.
func (r *Runner) SubmitEngine(o budget.Origin, engine string) (int64, bool, error) {
	if o == budget.OriginScheduled {
		return 0, false, ErrClosed
	}
	if !r.multi() {
		if engine != "" && engine != engineCode && engine != engineAll {
			return 0, false, ErrEngineMissing
		}
		return r.SubmitFrom(o)
	}
	conf := r.o.Settings()
	word := engine
	if word == "" {
		word = string(conf.Speedtest.AutomatedEngine)
	}
	if word != engineAll && !slices.Contains(r.Engines(), word) {
		return 0, false, ErrEngineMissing
	}
	plan := r.planFor(&conf, o, word)
	if len(plan) == 0 {
		return 0, false, ErrNotConfigured
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, false, ErrClosed
	}
	j := r.newJobLocked(o)
	j.gen.asked, j.gen.label = word, plan[0]
	w, err := r.lock.enqueue(j.id)
	if err != nil {
		r.dropJobLocked(j)
		return 0, false, err
	}
	r.wg.Add(1)
	go r.person(j, w)
	return j.id, w != nil, nil
}

// codeOf is the engine of a row of the job: the engine running, else the job's first planned
// engine (F-04b has no "all": brief M-04c P3), else for a held start the first plannable one.
func (r *Runner) codeOf(j *job) string {
	switch {
	case !r.multi():
		return engineCode
	case j.gen.current != "":
		return j.gen.current
	case j.gen.label != "":
		return j.gen.label
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen.heldCode != "" {
		return r.gen.heldCode
	}
	return engineCode
}

// versionOf is the engine_version of a row of the job: its engine's (R7).
func (r *Runner) versionOf(j *job) string {
	if m, ok := r.maker(r.codeOf(j)); ok && r.multi() {
		return m.Version
	}
	return r.o.EngineVersion
}

// keepRow: only iPerf3's scheduled busy or unreachable server writes no row; an HTTP engine's
// failure is stored (B2; Python runner.py 343-347).
func (r *Runner) keepRow(j *job) bool { return r.multi() && r.codeOf(j) != engineCode }

// generalStatusLocked adds the set and the last engine (R9); r.mu is held.
func (r *Runner) generalStatusLocked(st *Status) {
	if !r.multi() {
		return
	}
	st.Engines, st.LastEngine = r.Engines(), r.gen.lastEngine
	if r.gen.cron.on {
		st.Cron = r.gen.cron.expr
	}
	st.CronMissed, st.Gate, st.OoklaSafeMin = r.gen.cron.missed, r.gen.gate, OoklaSafeMin
	if r.o.OoklaGone != nil {
		st.OoklaGone = r.o.OoklaGone()
	}
}

// lastOf is general.LastRun over the runner's per-engine last runs (D4).
func (r *Runner) lastOf(code string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ms, ok := r.gen.lastRun[code]
	return ms, ok
}

// noteLast keeps code's last run when the job stored a row of it that is not skipped, and the
// status's last engine (D4, R9).
func (r *Runner) noteLast(j *job, code string, from int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range j.rows[from:] {
		r.gen.lastEngine = code
		if s.Stored && s.Status != statusSkipped {
			if r.gen.lastRun == nil {
				r.gen.lastRun = map[string]int64{}
			}
			r.gen.lastRun[code] = max(r.gen.lastRun[code], j.cycleTS)
		}
	}
}

// seedBound is how many of the store's newest rows seed the per-engine last runs (M-04b R11).
const seedBound = 200

// rowReader is the store's reading side (speedstore.Store).
// lastRuns notes in seen each engine's latest run (its cycle's time) on page p; skips do not count.
func lastRuns(seen map[string]int64, p speedstore.Page) {
	for _, row := range p.Rows {
		if row.Status == statusSkipped {
			continue
		}
		at := row.TS
		if row.CycleTS != nil {
			at = *row.CycleTS
		}
		seen[row.Engine] = max(seen[row.Engine], at)
	}
}

type rowReader interface {
	LastID() int64
	Rows(afterID int64, limit int) (speedstore.Page, error)
}

// seedLast reads the store's newest rows once for each engine's last run (D4); a store that
// cannot be read leaves them unknown (due).
func (r *Runner) seedLast() {
	r.mu.Lock()
	done := r.gen.seeded
	r.gen.seeded = true
	r.mu.Unlock()
	rr, ok := r.o.Store.(rowReader)
	if done || !ok {
		return
	}
	after := max(rr.LastID()-seedBound, 0)
	seen := map[string]int64{}
	for n := 0; n < seedBound; {
		p, err := rr.Rows(after, seedBound-n)
		if err != nil || len(p.Rows) == 0 {
			break
		}
		lastRuns(seen, p)
		n, after = n+len(p.Rows), p.Rows[len(p.Rows)-1].ID
		if !p.More {
			break
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen.lastRun == nil {
		r.gen.lastRun = map[string]int64{}
	}
	for c, at := range seen {
		r.gen.lastRun[c] = max(r.gen.lastRun[c], at)
	}
}

// ErrServerNotListed refuses a server that is not one of the configured iPerf3 servers.
var ErrServerNotListed = errors.New("runner: the server is not one of the configured iPerf3 servers")

// SubmitIperfServer is a person's run of one configured iPerf3 server ("test this server now",
// package AUTO): hostport must be target_host:target_port or an item of extra_servers, as the
// settings read now give them; nothing else is dialled.
func (r *Runner) SubmitIperfServer(o budget.Origin, hostport string) (int64, bool, error) {
	if o == budget.OriginScheduled {
		return 0, false, ErrClosed
	}
	want, ok := parseHostPort(hostport)
	if !ok || r.o.Engine == nil || !r.multi() {
		return 0, false, ErrServerNotListed
	}
	conf := r.o.Settings()
	if !slices.Contains(serversOf(conf.Iperf), want) {
		return 0, false, ErrServerNotListed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, false, ErrClosed
	}
	j := r.newJobLocked(o)
	j.gen.asked, j.gen.label, j.gen.server = engineCode, engineCode, want
	w, err := r.lock.enqueue(j.id)
	if err != nil {
		r.dropJobLocked(j)
		return 0, false, err
	}
	r.wg.Add(1)
	go r.person(j, w)
	return j.id, w != nil, nil
}
