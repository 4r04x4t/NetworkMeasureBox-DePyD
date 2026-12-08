package routerd

import (
	"context"
	"time"

	"nmb/internal/clock"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/speed"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// The speed foundation in the daemon (package SPD-1, brief SPD-1 R5, R14-R18, D4, D7, D9): the
// speed keys of nmb.conf read once at start, the result rows and usage counters of
// internal/speedstore (in memory, and on the stick when it is mounted; nothing in the run
// folder's tmpfs), the count of nmbd's own listening sockets, the verb
// speed.results for the root component, and what the status record shows of them. No engine
// runs yet; nothing here opens a network socket.

// stickCheckTicks: the stick is looked for every 12 ticks (one minute) and at start (D7).
const stickCheckTicks = 12

// SpeedDeps wires the speed foundation; the zero value leaves it out (the daemon then has no
// speed.results verb and its record no speed members).
type SpeedDeps struct {
	// Config reads the speed keys (speedconf.Read on the profile's path); nil: not read.
	Config func() speedconf.Settings
	// Stick opens the data stick's folder when it is mounted (speedstore.Mount.Open).
	Stick     func() (*statefile.Dir, error)
	StickRule statefile.FileRule
	// Enabled switches the store on.
	Enabled bool
	// Listening counts nmbd's own listening network sockets (netx.ListeningSockets; round 2,
	// F4): the filter cannot keep bind, listen and accept4 to unix sockets, so the record shows
	// any such socket. nil: not looked at.
	Listening func() (int, error)
	// Run wires the speed-test runner (package M-04a); a nil Engine: no test runs.
	Run RunDeps
	// opened is the tests' seam: it gets the store once it is open (DIAG-1 round 2).
	opened func(*speedstore.Store)
}

// RunDeps are the runner's parts the profile gives (brief M-04a R1, D5, D19): the engine, its
// record version, the unbound dialer, the link facts and the name resolver (nil: IP literals
// only). FirstDelay replaces the schedule's first wait (brief M-04b D8): only tests set it; the
// router profile leaves it 0.
type RunDeps struct {
	Engine        speed.Engine
	EngineVersion string
	Dial          speed.DialFunc
	Links         runner.Links
	Resolve       runner.ResolveFunc
	// General is the general build's engine set (package M-04c); empty on the router.
	General    runner.GeneralOptions
	FirstDelay time.Duration
	// Setup reads the box mode and a link's kind and ISP path for the rows (package SETUPCOL).
	Setup func(link string) runner.Setup
	// line is the tests' seam for the line state; nil: the daemon's outage engine.
	line func() string
}

// speedPart is the daemon's share of it.
type speedPart struct {
	conf    speedconf.Settings
	confSet bool
	store   *speedstore.Store
	failed  bool // the store could not be opened
	// listening is the last count of listening sockets; listenKnown whether it was read.
	listening   int64
	listenKnown bool
	// run is the speed-test runner (speedrun.go); nil: none.
	run *runner.Runner
	// read reads the settings fresh (SpeedDeps.Config) and notes what the read said of the web's
	// switch and override for the record (package RT-WEB-2); nil: not read.
	read func() speedconf.Settings
}

// startSpeed reads the settings and opens the store on the run folder; a failure is one line and
// the daemon goes on without the store.
func (dm *daemon) startSpeed(d SpeedDeps) {
	if inner := d.Config; inner != nil {
		d.Config = func() speedconf.Settings {
			s := inner()
			dm.web.seen.note(&s)
			return s
		}
		dm.speed.read = d.Config
		dm.speed.conf, dm.speed.confSet = d.Config(), true
		dm.noteRemovedEngines(dm.speed.conf)
	}
	dm.countListening()
	if !d.Enabled {
		return
	}
	conf := dm.speed
	st, err := speedstore.Open(speedstore.Options{Clock: dm.clock, Stick: d.Stick, StickRule: d.StickRule,
		Period: func() speedstore.Period { return periodOf(conf) }, Synced: dm.synced})
	if err != nil {
		dm.speed.failed = true
		dm.log.emit(record{level: levelWarn, event: "speed_store_failed", msg: "speed result store not opened"})
		return
	}
	dm.speed.store = st
	if d.opened != nil {
		d.opened(st)
	}
	dm.startRunner(d)
}

// countListening reads the count of listening sockets (at start and every minute).
func (dm *daemon) countListening() {
	if dm.speedDeps.Listening == nil {
		return
	}
	n, err := dm.speedDeps.Listening()
	dm.speed.listening, dm.speed.listenKnown = int64(n), err == nil
}

// periodOf is the [data_cap] period of the settings, or the default month from day 1.
func periodOf(p speedPart) speedstore.Period {
	if !p.confSet {
		return speedstore.Period{Kind: string(schema.DataCapPeriodMonth), ResetDay: 1}
	}
	return speedstore.Period{Kind: string(p.conf.DataCap.Period), ResetDay: int(p.conf.DataCap.ResetDay)}
}

// speedVerbs are the verbs of the store: speed.results for the root component only (D9).
func (dm *daemon) speedVerbs() []ipc.Verb {
	if dm.speed.store == nil {
		return nil
	}
	v := dm.speed.store.Verb(ipc.Callers{Components: []string{RootComponent}})
	v.Handle = dm.status.guarded(historyResults(v.Handle, dm.historyRows()))
	return openToBot(append([]ipc.Verb{v}, dm.runnerVerbs()...))
}

// speedTick looks for the stick every stickCheckTicks ticks.
func (dm *daemon) speedTick() {
	dm.runnerLog()
	if dm.ticks%stickCheckTicks != 0 {
		return
	}
	dm.countListening()
	if dm.speed.store != nil {
		dm.speed.store.Check()
	}
}

// stopSpeed ends the runner (its test in flight is cancelled) and closes the store at the stop,
// each waited for its share of what is left until until at most (DIAG-1: a test or a write to
// the stick may hold them); the runner's last lines are written after it. The store is sealed
// between the two, without a wait: a runner the stop had to leave (its test's last row and count
// wait on a stick that hangs, or the engine did not end in its share) starts no write to the
// stick after that, so none after the stop has returned (fault KF-0508).
func (dm *daemon) stopSpeed(until clock.Mono) {
	if run := dm.speed.run; run != nil {
		if !dm.bounded(run.Close, dm.left(until, speedCloseBound)) {
			dm.cutShort(cutSpeedRunner)
		}
		dm.runnerLog()
	}
	st := dm.speed.store
	if st == nil {
		return
	}
	st.Seal()
	if !dm.bounded(st.Close, dm.left(until, speedCloseBound)) {
		dm.cutShort(cutSpeedStore)
	}
}

// speedDetails are the record's speed members: codes, counts and flags only.
func (dm *daemon) speedDetails() []status.Member {
	var m []status.Member
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	if dm.speed.confSet {
		add("speed_config", string(dm.speed.conf.State))
		add("speed_config_issues", int64(len(dm.speed.conf.Issues)))
	}
	if dm.speed.listenKnown {
		add("listening_sockets", dm.speed.listening)
	}
	if dm.speed.failed {
		add("results_store", "failed")
	}
	// the store's snapshot: the record (also the one of the stop) never waits on the store's lock,
	// which a write to the stick holds (DIAG-1 round 2); before the first snapshot the members are
	// left out
	if f, tr, ok := dm.storeSnapshot(); ok {
		add("results_store", dm.durable.placeCode(f.ResultsStore))
		add("usage_store", dm.durable.placeCode(f.UsageStore))
		add("usage_reset_at_boot", f.UsageResetAtBoot)
		add("results_lost_at_restart", f.ResultsLostAtRestart)
		add("results_bad_lines", f.BadLines)
		add("speed_store_errors", int64(len(f.Errors)))
		// whether the usage windows were counted whole (M-04a round 2, B1): a cap fails closed
		// (data_count_failed) while the period is not known
		add("usage_period_known", tr.PeriodKnown)
		add("usage_day_known", tr.DayKnown)
		if tr.Reason != "" {
			add("usage_unknown_reason", tr.Reason)
		}
	}
	return append(m, dm.runnerDetails()...)
}

// storeSnapshot is the store's snapshot, or not ok without a store.
func (dm *daemon) storeSnapshot() (speedstore.Facts, speedstore.UsageTrust, bool) {
	if dm.speed.store == nil {
		return speedstore.Facts{}, speedstore.UsageTrust{}, false
	}
	return dm.speed.store.Snapshot()
}

// historyResults serves speed.results from read when it is not nil (the general build's
// database, samples_general.go): the file store's page gives the store code and the usage, its
// rows are replaced. A failed read leaves the file store's page.
func historyResults(h ipc.Handler, read func(int64, int) ([]speedstore.Row, bool, bool)) ipc.Handler {
	if read == nil {
		return h
	}
	return func(ctx context.Context, req *ipc.Request) (any, error) {
		out, err := h(ctx, req)
		page, ok := out.(speedstore.Page)
		if err != nil || !ok {
			return out, err
		}
		var a speedstore.Args
		if len(req.Args) > 0 && req.Decode(&a) != nil {
			return out, err
		}
		limit := a.Limit
		if limit <= 0 || limit > speedstore.MaxPageRows {
			limit = speedstore.MaxPageRows
		}
		if rows, more, got := read(a.AfterID, limit); got {
			page.Rows, page.More = rows, more
		}
		return page, nil
	}
}
