package routerd

import (
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/status"
	"nmb/internal/web/lite"
)

// The actions of the web page (package RT-WEB-2; docs/briefs/RT-WEB-2.md): read the speed
// settings, start and stop a speed test, change eight speed settings. They run on the web
// connection's goroutine and never call into the daemon's loop (measuring comes first): the
// runner's methods are safe from any goroutine, the settings are read fresh by the action itself,
// and the loop only reads this file's counters and takes its queued audit lines at its tick.
//
// What bounds them (brief D8), all on the monotonic clock, in the order they are checked:
//   - one action at a time: a second one while the first is in work is refused (busy). So at most
//     one web goroutine can wait on the data stick, however many clients ask.
//   - every action, the read of the settings too: of each session at most askMost in askWindow
//     get any further, and of all sessions together at most askAll (fix round 3: a session has
//     its own share, so one that asks without end cannot take the others' places). Only those
//     reach root's file, the stick or the runner; the others cost no file access.
//   - root's switch ([web] actions), read fresh: actions_off comes before every limit below.
//   - settings: at least settingsGap between accepted changes, at most settingsPerHour in an hour
//     (a save that changes nothing counts: its password was checked).
//   - tests: none while a test the page started is not done, at least testGap after its end and
//     between two starts, at most testsPerHour in an hour; a start the runner refuses (no server,
//     queue full) counts like one it takes. A stop at most once in stopGap.
//
// The order of a save's checks after those: the form, every value, the stick, the password, the
// write. Nothing before the password costs a hash, and nothing is written before the password is
// right.

const (
	settingsGap     = 10 * time.Second
	settingsPerHour = 12
	testGap         = 60 * time.Second
	testsPerHour    = 6
	stopGap         = 5 * time.Second
	actionWindow    = time.Hour
	askMost         = 4
	askWindow       = 10 * time.Second
	// askSessions is how many sessions have a share at a time: the login keeps no more sessions
	// (internal/web/login MaxSessions; a test holds the two together). askAll is the ceiling of
	// all sessions together: every session's whole share, so it holds no live session back, and
	// it bounds what sessions made anew in the window (a login each, with the password, at most
	// one a second) can add.
	askSessions = 8
	askAll      = askMost * askSessions
	// webJobsKept: the stop cancels the last tests the page started, never another one.
	webJobsKept = 4
	// auditQueue bounds the audit lines that wait for the loop; a line over it is counted.
	auditQueue = 8
)

// The states of the page's newest test.
const (
	jobStateQueued  = "queued"
	jobStateRunning = "running"
	jobStateDone    = "done"
)

// actAnswer is one action's outcome inside this file.
type actAnswer = lite.ActionAnswer

// webActions is lite.Actions for the daemon.
type webActions struct {
	clk   clock.Clock
	from  clock.Mono                // the limits' times count from here
	conf  func() speedconf.Settings // root's file and the override, read fresh
	file  WebSettings
	table *speedconf.WebTable
	run   jobRunner // nil: the build has no runner

	mu       sync.Mutex // guards the fields below; never held during a read, a write or a hash
	busy     bool
	asks     rate               // all sessions together
	shares   [askSessions]share // each session's own
	changes  rate
	tests    rate
	stops    rate
	jobs     [webJobsKept]int64 // the tests the page started, newest first; 0: none (a job's id is never 0)
	jobState string             // the newest one's state as last seen: queued, running or done
	doneAt   time.Duration      // when it was seen done
	publish  bool               // the record changed: one publish at the next tick
	lines    []record
	dropped  int64
	nChanges int64
	nTests   int64
	nStops   int64 // counted for the audit's sake; not in the record
	nSystem  int64
	sys      *sysPart // the firmware update and factory reset (websystem.go); nil: none
	nRefused int64
}

func newWebActions(clk clock.Clock, conf func() speedconf.Settings, file WebSettings, run jobRunner) *webActions {
	return &webActions{clk: clk, from: clk.Mono(), conf: conf, file: file, table: speedconf.NewWebTable(file.Limits), run: run,
		asks:    rate{window: askWindow, most: askAll},
		changes: rate{gap: settingsGap, window: actionWindow, most: settingsPerHour},
		tests:   rate{gap: testGap, window: actionWindow, most: testsPerHour},
		stops:   rate{gap: stopGap, window: stopGap, most: 1}}
}

// The small steps below are used at many places and are kept out of line (go:noinline): inlined,
// each copy of a lock, a limit or a queued line costs the router build more text than the call.

// lock takes mu and returns the monotonic time since the actions were made.
//
//go:noinline
func (a *webActions) lock() time.Duration {
	a.mu.Lock()
	return a.clk.Mono().Sub(a.from)
}

//go:noinline
func (a *webActions) unlock() { a.mu.Unlock() }

// Fields are the settings form's field names (lite.Actions).
func (a *webActions) Fields() []string { return a.table.Fields() }

// Do runs one action of a session (lite.Actions): the place of the one action in work and the
// limits of the requests (which need no file), then the settings read fresh and root's switch,
// then the action with its own limit. A start and a stop need [web] actions = test, the others
// all. A change makes the fields' values their canonical texts.
//
// A start: the runner takes the measurement lock or a queue place before this returns (KF-0387),
// and the page's own limit holds while this action has the one place in work: two requests in
// the same instant give one job. A stop cancels the tests the page started that are not done,
// never another job: a session cannot cancel a scheduled test or one started over ssh.
func (a *webActions) Do(r lite.ActionRequest) (ans lite.ActionAnswer) {
	entered := a.enter(&ans, r.Session)
	defer a.leave(&ans, entered)
	if !entered {
		return ans
	}
	conf := a.conf()
	switch got := conf.Web.Actions; {
	case r.Kind >= lite.ActionSystem: // the system actions (websystem.go) check root's switch themselves
		a.system(&ans, &conf, r)
	case got != speedconf.ActionsAll && (got != speedconf.ActionsTest || r.Kind < lite.ActionRun):
		ans.Code = lite.ActActionsOff
	case r.Kind == lite.ActionSettings:
		a.body(&ans, &conf)
	case a.run == nil && r.Kind >= lite.ActionRun:
		ans.Code = lite.ActUnavailable
	case r.Kind == lite.ActionRun:
		a.start(&ans)
	case r.Kind == lite.ActionStop:
		a.stop(&ans)
	default:
		a.change(&ans, &conf, r.Kind == lite.ActionReset, r.Fields, r.Confirm)
	}
	return ans
}

// share is one session's share of the requests: the session's number (lite.ActionRequest), when
// it last asked, and its limit.
type share struct {
	session uint64
	used    time.Duration
	asks    rate
}

// shareOf is the share of a session; mu is held. A session without one takes a place never used
// (they are the last ones: a place is never given back), or the place of the session that asked
// longest ago. There are as many places as the login keeps sessions, so a live session loses
// its place only when more sessions were made after it than the login keeps; it then starts a
// new share, and askAll bounds what that adds.
func (a *webActions) shareOf(session uint64, now time.Duration) *share {
	at := &a.shares[0]
	for i := range a.shares {
		s := &a.shares[i]
		if s.asks.window == 0 {
			at = s
			break
		}
		if s.session == session {
			s.used = now
			return s
		}
		if s.used < at.used {
			at = s
		}
	}
	*at = share{session: session, used: now, asks: rate{window: askWindow, most: askMost}}
	return at
}

// enter takes the one place of an action in work and counts the request in its session's share
// and in the limit of all sessions; false: refused, and ans says how. A refusal here costs no
// file access. The answer is made under the lock (fix round 3: it was read after it).
func (a *webActions) enter(ans *actAnswer, session uint64) (entered bool) {
	now := a.lock()
	if a.busy {
		ans.Code, ans.Retry = lite.ActBusy, time.Second
	} else if s := a.shareOf(session, now); !limited(ans, max(s.asks.wait(now), a.asks.wait(now))) {
		s.asks.add(now)
		a.asks.add(now)
		a.busy, entered = true, true
	}
	a.unlock()
	return entered
}

// leave frees the place of the action in work (a refused request never had it) and counts a
// refusal. A refusal does not ask for a record: the count is in the next one that is published
// anyway (fix round 3: refused requests could have a record published at every tick).
func (a *webActions) leave(ans *actAnswer, entered bool) {
	a.lock()
	if entered {
		a.busy = false
	}
	if ans.Code != "" || ans.Login != nil {
		a.nRefused++
	}
	a.unlock()
}

// limited makes ans the refusal of a rate limit that still has wait to go.
//
//go:noinline
func limited(ans *actAnswer, wait time.Duration) bool {
	if wait > 0 {
		ans.Code, ans.Retry = lite.ActRateLimited, wait
	}
	return wait > 0
}

// limit asks one of the limits for a place: the wait when it has none (counted is then not
// changed), 0 when the event may go on; count says whether a place that is there is taken.
func (a *webActions) limit(r *rate, count bool) time.Duration {
	now := a.lock()
	wait := r.wait(now)
	if count {
		wait = r.take(now)
	}
	a.unlock()
	return wait
}

// settingsBody is the answer of GET /api/settings and of an accepted change.
type settingsBody struct {
	Actions string `json:"actions"`
	// WebSettings is the override's state (speedconf's Override* states), Code why it is refused.
	WebSettings string               `json:"web_settings"`
	Code        string               `json:"web_settings_code,omitempty"`
	Values      []speedconf.WebValue `json:"values"`
}

//go:noinline
func (a *webActions) body(ans *actAnswer, conf *speedconf.Settings) {
	ans.Body = settingsBody{Actions: conf.Web.Actions, WebSettings: conf.Override.State, Code: conf.Override.Code, Values: a.table.View(conf)}
}

// change is a save or a reset: the settings' limit, the form and every value, the stick, the
// password, the write. A value equal to the effective one is no change: it is not stored and
// its source stays (root's later edit of that key still counts); a save of such values alone
// writes nothing, and counts in the limit like one that did, since its password was checked.
func (a *webActions) change(ans *actAnswer, conf *speedconf.Settings, reset bool, fields []lite.Field, confirm lite.Confirm) {
	if limited(ans, a.limit(&a.changes, false)) || (!reset && !a.checkFields(ans, conf, fields)) {
		return
	}
	if conf.Override.State == speedconf.OverrideNoStick {
		ans.Code = lite.ActNoStick
		return
	}
	if got := confirm(); got.Result != lite.LoginOK {
		ans.Login = &got
		return
	}
	event, msg, what := "web_settings_reset", "speed settings of the web page removed", fileRemove
	var values []kv
	var data []byte
	if !reset {
		event, msg, what = "web_settings_changed", "speed settings changed from the web page", fileWrite
		view := a.table.View(conf)
		if values = a.changed(view, fields); values == nil {
			event = "" // nothing to write
		}
		data = a.table.Encode(view)
	}
	var err error
	if event != "" {
		_, err = a.file.use(what, data)
	}
	switch {
	case errors.Is(err, speedconf.ErrNoStick):
		ans.Code = lite.ActNoStick
		return
	case err != nil:
		ans.Code = lite.ActStoreFailed
		return
	}
	a.limit(&a.changes, true)
	if event != "" {
		a.audit(event, msg, values, &a.nChanges)
	}
	read := a.conf()
	a.body(ans, &read)
}

// checkFields checks every field of a save against the table and root's locks and makes each
// value its canonical text; false: the refusal of the first bad field is in ans (nothing is
// clamped, nothing kept).
func (a *webActions) checkFields(ans *actAnswer, conf *speedconf.Settings, fields []lite.Field) bool {
	if len(fields) == 0 {
		ans.Code = lite.ActBadForm
		return false
	}
	for i := range fields {
		f := &fields[i]
		canon, code := a.table.Check(f.Name, f.Value)
		if code == "" && a.table.Locked(f.Name, conf) {
			code = speedconf.CodeLockedByFile
		}
		if code != "" {
			ans.Code, ans.Field, ans.Reason = lite.ActInvalid, f.Name, code
			return false
		}
		f.Value = canon
	}
	return true
}

// changed puts the checked fields that differ from the effective values into view as the web's
// (what the override then holds: these and the values it had) and gives the audit line's values:
// the names of the changed fields and the new values of those that are not personal data; never
// the server's address, the password or the token. nil: no field differs.
func (a *webActions) changed(view []speedconf.WebValue, fields []lite.Field) []kv {
	keys, values := "", []kv{{"keys", ""}}
	for i := range view {
		v := &view[i]
		for _, f := range fields {
			if f.Name != v.Field || f.Value == v.Value {
				continue // another field, or the effective value already
			}
			v.Value, v.Source = f.Value, speedconf.SourceWeb
			keys += "," + f.Name
			if !a.table.Personal(f.Name) {
				values = append(values, kv{f.Name, f.Value})
			}
		}
	}
	if keys == "" {
		return nil
	}
	values[0].v = keys[1:]
	return values
}

// audit counts an accepted action in count and queues its line for the loop (never the password,
// the token or a personal value); a line over the queue's bound is dropped and counted.
//
//go:noinline
func (a *webActions) audit(event, msg string, values []kv, count *int64) {
	a.lock()
	*count++
	a.publish = true
	if len(a.lines) >= auditQueue {
		a.dropped++
	} else {
		a.lines = append(a.lines, record{level: levelInfo, event: event, msg: msg, values: values})
	}
	a.unlock()
}

// webRunBody is the answer of an accepted start.
type webRunBody struct {
	JobID  int64 `json:"job_id"`
	Queued bool  `json:"queued"`
}

// start is Run after root's switch: the tests' limit (none while a test of the page is not done,
// testGap after its end and between two starts, testsPerHour in an hour), then the runner. A
// start that gets to the runner counts in the limit whatever the runner answers.
func (a *webActions) start(ans *actAnswer) {
	now := a.lock()
	state := a.watchJob(now)
	wait := a.tests.wait(now)
	if state == jobStateDone {
		wait = max(wait, testGap-(now-a.doneAt))
	}
	asked := state != "" && state != jobStateDone
	if !asked && wait <= 0 {
		a.tests.add(now)
	}
	a.unlock()
	if asked {
		ans.Code = lite.ActAlreadyAsked
		return
	}
	if limited(ans, wait) {
		return
	}
	id, queued, err := a.run.SubmitFrom(budget.OriginWeb)
	switch {
	case errors.Is(err, runner.ErrNotConfigured):
		ans.Code = lite.ActNotConfigured
	case errors.Is(err, runner.ErrQueueFull):
		ans.Code = lite.ActQueueFull
	case err != nil:
		ans.Code = lite.ActUnavailable
	default:
		a.lock()
		copy(a.jobs[1:], a.jobs[:])
		a.jobs[0] = id
		a.jobState = jobStateRunning
		if queued {
			a.jobState = jobStateQueued
		}
		a.unlock()
		a.audit("web_test_started", "speed test started from the web page", []kv{{"job_id", id}}, &a.nTests)
		ans.Accepted, ans.Body = lite.ActAccepted, webRunBody{JobID: id, Queued: queued}
	}
}

// watchJob looks at the page's newest test and notes when it is seen done ("": none was
// started); mu is held, now is lock's. A job the runner no longer knows is done.
func (a *webActions) watchJob(now time.Duration) string {
	if a.jobs[0] == 0 || a.jobState == jobStateDone {
		return a.jobState
	}
	state := jobStateDone
	if v, ok := a.run.Job(a.jobs[0]); ok && (v.State == jobStateQueued || v.State == jobStateRunning) {
		state = v.State
	}
	if state != a.jobState {
		a.publish = true
	}
	if a.jobState = state; state == jobStateDone {
		a.doneAt = now
	}
	return state
}

// stopBody is the answer of a stop.
type stopBody struct {
	Stopped []int64 `json:"stopped"`
}

// stop is Stop after root's switch: at most once in stopGap (asked for, not only accepted), and
// only the jobs the page started.
func (a *webActions) stop(ans *actAnswer) {
	if limited(ans, a.limit(&a.stops, true)) {
		return
	}
	a.lock()
	jobs := a.jobs
	a.unlock()
	stopped := []int64{}
	for _, id := range jobs {
		if id != 0 { // never the runner's "every job" (id 0)
			stopped = append(stopped, a.run.Stop(id)...)
		}
	}
	if len(stopped) > 0 {
		a.audit("web_test_stopped", "speed test stopped from the web page", nil, &a.nStops)
	}
	ans.Body = stopBody{Stopped: stopped}
}

// tick is the loop's share: the queued audit lines, how many were dropped, and whether the
// record must be published at the next tick (a test of the page is not done, or something
// changed since the last tick).
func (a *webActions) tick() (lines []record, dropped int64, dirty bool) {
	now := a.lock()
	state := ""
	if a.run != nil {
		state = a.watchJob(now)
	}
	lines, dropped, dirty = a.lines, a.dropped, a.publish || (state != "" && state != jobStateDone)
	a.lines, a.dropped, a.publish = nil, 0, false
	a.unlock()
	return lines, dropped, dirty
}

// members are the actions' members of the status record: codes and counts.
func (a *webActions) members() []status.Member {
	a.lock()
	m := countMember(nil, "web_settings_changes", a.nChanges)
	m = countMember(m, "web_tests_started", a.nTests)
	m = countMember(m, "web_action_refused", a.nRefused)
	m = countMember(m, "web_system_actions", a.nSystem)
	if a.jobs[0] != 0 {
		m = append(countMember(m, "web_job_id", a.jobs[0]), status.Member{Name: "web_job_state", Value: a.jobState})
	}
	a.unlock()
	return m
}
