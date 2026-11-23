package routerd

import (
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
)

// The speed foundation in the daemon (package SPD-1, brief SPD-1 R5, R14-R18, D4, D7, D9): the
// speed keys of nmb.conf read once at start, the result rows and usage counters of
// internal/speedstore (the run folder's ring, the stick's when it is mounted), the verb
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
}

// speedPart is the daemon's share of it.
type speedPart struct {
	conf    speedconf.Settings
	confSet bool
	store   *speedstore.Store
	failed  bool // the store could not be opened
}

// startSpeed reads the settings and opens the store on the run folder; a failure is one line and
// the daemon goes on without the store.
func (dm *daemon) startSpeed(d SpeedDeps) {
	if d.Config != nil {
		dm.speed.conf, dm.speed.confSet = d.Config(), true
	}
	if !d.Enabled {
		return
	}
	rule := dm.rule
	conf := dm.speed
	st, err := speedstore.Open(speedstore.Options{Clock: dm.clock, Run: dm.dir, RunRule: rule, Stick: d.Stick,
		StickRule: d.StickRule, Period: func() speedstore.Period { return periodOf(conf) }})
	if err != nil {
		dm.speed.failed = true
		dm.log.emit(record{level: levelWarn, event: "speed_store_failed", msg: "speed result store not opened"})
		return
	}
	dm.speed.store = st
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
	v.Handle = dm.status.guarded(v.Handle)
	return []ipc.Verb{v}
}

// speedTick looks for the stick every stickCheckTicks ticks.
func (dm *daemon) speedTick() {
	if dm.speed.store != nil && dm.ticks%stickCheckTicks == 0 {
		dm.speed.store.Check()
	}
}

// stopSpeed closes the store at the stop.
func (dm *daemon) stopSpeed() {
	if dm.speed.store != nil {
		dm.speed.store.Close()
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
	if dm.speed.failed {
		add("results_store", "failed")
	}
	if st := dm.speed.store; st != nil {
		f := st.Facts()
		add("results_store", f.ResultsStore)
		add("usage_store", f.UsageStore)
		add("usage_reset_at_boot", f.UsageResetAtBoot)
		add("results_bad_lines", f.BadLines)
		add("speed_store_errors", int64(len(f.Errors)))
	}
	return m
}
