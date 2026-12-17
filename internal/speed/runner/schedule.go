package runner

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/sched"
)

// The schedule (package M-04b, brief M-04b R2-R6, R9-R15): the decision is internal/speed/sched's;
// here are its state, its loop and its timer. Every time of it is on the monotonic clock: a due
// time is base + wait, base the start of the last job that took the lock (the runner's start
// before the first; a person's engine run moves it too). The wall clock is read for a quiet
// window's minute of the day and for the timestamps the status shows, never for a wait.

// Outcomes of the schedule's last evaluation that did something (speed_sched_last).
const schedHeld = "held" // a due start was held back; a job's outcome is ok, error or skipped

// schedState is the schedule's state; r.mu guards it.
type schedState struct {
	state string
	// refused is the settings' refusal (key, issue code, line) while state is refused.
	refused  sched.Config
	interval time.Duration
	base     clock.Mono
	n        uint64 // how many bases there were: 0 until the first job with an engine run or person's run
	first    sched.Start
	// firstFrom is the time from the base to the moment the first wait counts from: 0 for the
	// start itself, later when the last run's age became known only then (round 2, F7).
	firstFrom time.Duration
	firstDone bool // the last run's age was looked for with a synced clock
	boot      string
	// due is the next evaluation that may start a test: the due time, or the next try of a start
	// that is held back.
	due      clock.Mono
	dueKnown bool
	synced   bool // the clock's sync state at the last evaluation
	// read is what the last evaluation read of the settings file (state, reason, hash).
	read readKey

	lastRunTS  int64 // wall ms of the last scheduled job's start, kept only from a synced clock; 0: none
	last       string
	lastReason string
	lastAt     clock.Mono
	runs       uint64
	held       sched.Hold // the hold of the newest evaluation ("" after a job)
	holdUntil  clock.Mono // budget exhaustion backoff until settings change, UTC day rollover, or interval
	holdDay    int        // UTC date (year*400 + yearday) when holdUntil was armed
	skips      [sched.NHolds]uint64
	noted      [sched.NHolds]clock.Mono // when each hold last wrote a row
}

// readKey tells two reads of the settings file apart.
type readKey struct {
	state, reason string
	sum           uint64
}

// settle is the wait before the settings are read again after a read that differed from the one
// before it (round 2): a file caught half-written, cut at a line end, reads as a valid shorter
// file; no test starts on settings that were not read the same twice in a row.
const settle = 10 * time.Second

// holdIndex is the place of a hold's counter: its place in sched.Holds().
func holdIndex(h sched.Hold) int {
	for i, o := range sched.Holds() {
		if o == h {
			return i
		}
	}
	return sched.NHolds - 1
}

// startFacts is what the first wait may use (brief M-04b R11): whether this start is within
// sched.FreshBoot of the boot, and the age of the store's newest run when the clock is synced.
func (r *Runner) startFacts() (s sched.Start, boot string, done bool) {
	b, ok := r.o.Clock.Boot()
	if !ok {
		return s, "", true
	}
	s.Fresh = b.Ms >= 0 && b.Ms < sched.FreshBoot.Milliseconds()
	if !s.Fresh || !r.synced() {
		return s, b.Boot, !s.Fresh
	}
	s.AgeKnown, s.Age = r.lastRunAge()
	return s, b.Boot, true
}

// lastRunAge is the age of the store's newest run by the wall clock (the caller knows it synced);
// not known without a run or for one in the future.
func (r *Runner) lastRunAge() (bool, time.Duration) {
	ts, known := r.o.Store.LastRun()
	wall := r.o.Clock.Wall().UnixMilli()
	if !known || ts > wall {
		return false, 0
	}
	return true, time.Duration(wall-ts) * time.Millisecond
}

// lateFirstLocked is the restart rule for a box whose clock is set only after nmbd started (a
// router without RTC; round 2, F7): at the first evaluation with a synced clock, while no job has
// started and the boot is still younger than sched.FreshBoot, the last run's age is looked for
// once, and the first wait then counts from this moment (never under min(interval, FreshBoot)
// from here, never over one interval from here).
func (r *Runner) lateFirstLocked(now clock.Mono, synced bool) {
	s := &r.sched
	if s.firstDone || s.n != 0 || !synced {
		return
	}
	s.firstDone = true
	if b, ok := r.o.Clock.Boot(); !ok || b.Ms >= sched.FreshBoot.Milliseconds() {
		return
	}
	if known, age := r.lastRunAge(); known {
		s.first.AgeKnown, s.first.Age, s.firstFrom = true, age, now.Sub(s.base)
	}
}

// synced asks for the clock's sync state: not known is not synced; no source is a board whose
// clock keeps time (the tests, as speedstore.Options.Synced).
func (r *Runner) synced() bool {
	if r.o.Synced == nil {
		return true
	}
	synced, known := r.o.Synced()
	return synced && known
}

// line is the outage engine's line state; without one it is not known.
func (r *Runner) line() string {
	if r.o.Line == nil {
		return ""
	}
	return r.o.Line()
}

// loop is the schedule's goroutine: it sleeps until the due time, at most sched.Retry, and
// evaluates.
func (r *Runner) loop(t clock.Timer) {
	defer r.wg.Done()
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C():
		}
		t.Reset(r.evaluate())
	}
}

// evaluate reads the settings (KF-0242), works out the due time, and when it has come judges
// the start and runs the job. It returns how long to sleep.
func (r *Runner) evaluate() time.Duration {
	conf := r.o.Settings()
	c := sched.ConfigOf(conf, len(serversOf(conf.Iperf)))
	r.generalConfig(&c, &conf)
	synced := r.synced()
	now := r.o.Clock.Mono()
	if d, ok := r.cronStep(c, &conf, synced, now); ok {
		return d // the general build's cron schedule (package AUTO)
	}
	due, armed, settled := r.arm(c, synced, now, readKey{string(conf.State), conf.Reason, conf.Sum})
	retry := sched.Retry(c.Interval)
	switch {
	case !armed:
		return retry
	case now.Before(due):
		return min(due.Sub(now), retry)
	case !settled:
		return settle
	}
	held, waiting := r.lock.state()
	in := sched.Inputs{Line: r.line(), Busy: held != 0 || waiting > 0 || r.heavyBusy(), Synced: synced}
	if c.Quiet.Set && synced {
		in.Minute = sched.MinuteOf(r.localWall())
	}
	if h := sched.Judge(c, in); h != sched.HoldNone {
		r.hold(h, now, retry)
		return retry
	}
	if r.emptyPlan(&conf) {
		return 0 // no engine is due: the cycle passes without a job (brief M-04c R2)
	}
	switch r.scheduled(c, &conf, now) {
	case jobBusy:
		r.hold(sched.HoldBusy, now, retry)
		return retry
	case jobHeld:
		return retry
	}
	return 0 // evaluate again at once: the next due time with the settings of now
}

// localWall is the wall clock in the box's zone (UTC when it has none).
func (r *Runner) localWall() time.Time {
	loc, _ := r.o.Clock.Location()
	if loc == nil {
		return r.o.Clock.Wall().UTC()
	}
	return r.o.Clock.Wall().In(loc)
}

// arm notes the settings' schedule and gives the due time; armed is false in every state that
// starts nothing; settled says whether the settings file read the same as at the evaluation
// before.
func (r *Runner) arm(c sched.Config, synced bool, now clock.Mono, read readKey) (due clock.Mono, armed, settled bool) {
	var day int
	if synced {
		day = utcDayKey(r.o.Clock.Wall())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
	settled, s.read = read == s.read, read
	s.state, s.refused, s.interval, s.synced = c.State, c, c.Interval, synced
	if c.State != sched.StateWaiting || r.closed {
		s.dueKnown = false
		s.holdUntil, s.holdDay = clock.Mono{}, 0
		return clock.Mono{}, false, settled
	}
	r.lateFirstLocked(now, synced)
	due = r.clampHoldLocked(s.base.Add(r.waitLocked(c)), now, day, settled)
	if now.Before(due) || !s.dueKnown {
		s.due, s.dueKnown = due, true // once it has come, the status shows the next try (hold)
	}
	return due, true, settled
}

func (r *Runner) clampHoldLocked(due, now clock.Mono, day int, settled bool) clock.Mono {
	s := &r.sched
	if s.holdUntil.IsZero() {
		return due
	}
	if !settled || (day != 0 && s.holdDay != 0 && day != s.holdDay) || !now.Before(s.holdUntil) {
		s.holdUntil, s.holdDay = clock.Mono{}, 0
		return due
	}
	if due.Before(s.holdUntil) {
		return s.holdUntil
	}
	return due
}

func utcDayKey(t time.Time) int {
	u := t.UTC()
	return u.Year()*400 + u.YearDay()
}

// waitLocked is the wait from the base to the due time: the first wait of a start, else the
// interval, each with its jitter; Options.FirstDelay replaces the first wait whole.
func (r *Runner) waitLocked(c sched.Config) time.Duration {
	s := &r.sched
	if s.n == 0 {
		if r.o.FirstDelay > 0 {
			return r.o.FirstDelay
		}
		return s.firstFrom + sched.FirstWait(c.Interval, s.first) + sched.Jitter(s.boot, 0, c.Interval, c.JitterPct)
	}
	return c.Interval + sched.Jitter(s.boot, s.n, c.Interval, c.JitterPct)
}

// rebase makes at the base of the next due time when it is later than the base (a job's start,
// or a person's engine run: brief M-04b R12).
func (r *Runner) rebase(at clock.Mono) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sched.holdUntil, r.sched.holdDay = clock.Mono{}, 0
	if at.After(r.sched.base) {
		r.sched.base = at
		r.sched.n++
	}
}

// hold books a due start that was held back (brief M-04b R5, R6, R9, R16), before its job or by
// a job that reached no engine: its counter, the status's last outcome, the next try (in retry),
// one log line when the reason changes, and for the line's holds and busy a skipped row, at
// most one per reason in capNoteEvery. It is never a result: the last result of the status stays.
func (r *Runner) hold(h sched.Hold, now clock.Mono, retry time.Duration) {
	i := holdIndex(h)
	r.mu.Lock()
	s := &r.sched
	s.skips[i]++
	s.last, s.lastReason, s.lastAt = schedHeld, string(h), now
	s.due, s.dueKnown = r.o.Clock.Mono().Add(retry), true
	changed := s.held != h
	s.held = h
	row := h.Row() && (s.noted[i].IsZero() || now.Sub(s.noted[i]) >= capNoteEvery)
	if row {
		s.noted[i] = now
	}
	r.mu.Unlock()
	if changed {
		r.logq.add(logLine{level: levelInfo, event: "speed_sched_hold", values: []kv{{"reason", string(h)}}})
	}
	if row {
		r.heldRow(h)
	}
}

// heldRow stores the skipped row of a held start: the facts only, no job, no value.
func (r *Runner) heldRow(h sched.Hold) {
	ts := r.o.Clock.Wall().UnixMilli()
	j := &job{origin: budget.OriginScheduled, cycleTS: ts}
	row := r.baseRow(j, rowBase{ts: ts}, statusSkipped, speed.Reason(h))
	row.DurationMs = nil
	r.append(row, nil, runnerRaw(j, nil, false))
}

// What became of a due start that was not held before its job.
const (
	jobRan  = iota // the job reached an engine: the interval's run
	jobHeld        // the job reached no engine: a hold, tried again
	jobBusy        // a person's job took the lock since the evaluation
)

// scheduled runs one scheduled job on the schedule's goroutine, with the settings the evaluation
// read.
func (r *Runner) scheduled(c sched.Config, conf *speedconf.Settings, now clock.Mono) int {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return jobRan
	}
	j := r.newJobLocked(budget.OriginScheduled)
	if !r.lock.tryAcquire(j.id) {
		r.dropJobLocked(j)
		r.mu.Unlock()
		return jobBusy
	}
	s := &r.sched
	s.state, s.dueKnown = sched.StateRunning, false
	var startTS int64
	if s.synced { // a wall time is kept only from a clock that is set at that moment
		startTS = r.o.Clock.Wall().UnixMilli()
	}
	r.mu.Unlock()
	func() {
		defer r.lock.release(j.id)
		defer r.recoverJob(j)
		r.execute(j, conf)
	}()
	if j.engines == 0 {
		r.heldJob(j, c)
		return jobHeld
	}
	r.ran(j, c, now, startTS)
	return jobRan
}

func isBudgetExhausted(h sched.Hold) bool {
	return h == sched.HoldCapReached || h == sched.HoldDailyLimit || h == sched.HoldDataBudget
}

// heldJob books a scheduled job that reached no engine (round 2, F3): it is a hold with the
// reason of its last row, not the interval's run: the base stays, and it is tried again.
// Terminal budget holds back off for the full schedule interval (waking early on settings or UTC day change).
func (r *Runner) heldJob(j *job, c sched.Config) {
	reason, now, wall := "", r.o.Clock.Mono(), r.o.Clock.Wall()
	r.mu.Lock()
	r.sched.state = sched.StateWaiting
	if n := len(j.rows); n > 0 {
		reason = j.rows[n-1].ReasonCode
	}
	h := sched.HoldOf(reason)
	wait := sched.Retry(c.Interval)
	if isBudgetExhausted(h) && c.Interval > wait {
		wait = c.Interval
		r.sched.holdUntil = now.Add(wait)
		r.sched.holdDay = 0
		if r.sched.synced {
			r.sched.holdDay = utcDayKey(wall)
		}
	}
	r.mu.Unlock()
	r.hold(h, now, wait)
}

// ran books a scheduled job that reached an engine: the interval's run. Its start is the base;
// when the job ran past its next due time the base moves on by whole intervals (a start that
// came due while the job ran is dropped).
func (r *Runner) ran(j *job, c sched.Config, start clock.Mono, startTS int64) {
	now := r.o.Clock.Mono()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
	if start.After(s.base) {
		s.base = start
	}
	s.n, s.runs, s.held, s.lastRunTS = s.n+1, s.runs+1, sched.HoldNone, startTS
	s.holdUntil, s.holdDay = clock.Mono{}, 0
	s.state, s.last, s.lastReason, s.lastAt = sched.StateWaiting, j.outcome, "", now
	if n := len(j.rows); n > 0 {
		s.lastReason = j.rows[n-1].ReasonCode
	}
	if over := now.Sub(s.base.Add(r.waitLocked(c))); over >= 0 && c.Interval > 0 {
		s.base = s.base.Add((over/c.Interval + 1) * c.Interval)
	}
	// the due time is known with the state: a status read between here and the evaluation that
	// follows at once never sees "waiting" without it
	s.due, s.dueKnown = s.base.Add(r.waitLocked(c)), true
}

// execute runs a job that holds the lock: each server in turn, with the settings of now
// (KF-0242); a server whose deadline would pass the cycle bound is not started, and a run ended
// by the job's context ends the job (M-04 3.1 point 4, 3.11). A scheduled job looks at the line
// again before each server and ends without a row for the rest when it is not up (brief M-04b
// R5, D11).
func (r *Runner) execute(j *job, read *speedconf.Settings) {
	r.setRunning(j)
	var conf speedconf.Settings
	if read != nil {
		conf = *read // the schedule's: the settings its evaluation read and judged
	} else {
		conf = r.o.Settings()
	}
	if r.executeSet(j, conf) {
		return
	}
	servers, plan := serversOf(conf.Iperf), planOf(conf.Iperf)
	if len(servers) == 0 {
		r.noRow(j, reasonNotConfigured, "")
		r.finish(j, outcomeSkipped, reasonNotConfigured)
		return
	}
	for i, s := range servers {
		if j.ctx.Err() != nil {
			if i == 0 { // stopped before its first server: one aborted row (round 2 minor 4)
				r.abortRow(j, "", r.o.Clock.Wall().UnixMilli(), clock.Mono{}, causeOf(j.ctx), nil)
			}
			break
		}
		if r.o.Clock.Mono().Add(deadlineOf(plan)).Sub(j.lockAt) > cycleBound {
			r.noRow(j, reasonCycleTime, s.host)
			break
		}
		if h := r.lineHold(j); h != sched.HoldNone {
			r.noRow(j, speed.Reason(h), s.host)
			break
		}
		if aborted := r.runServer(j, s, plan, conf); aborted {
			break
		}
	}
	r.finish(j, "", "")
}

// lineHold is the line's hold of a scheduled job; a person's job is not held by the line.
func (r *Runner) lineHold(j *job) sched.Hold {
	if j.origin != budget.OriginScheduled {
		return sched.HoldNone
	}
	return sched.JudgeLine(r.line())
}
