package runner

import (
	"time"

	"nmb/internal/clock"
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
	state    string
	key      string // the refused key of sched.StateRefused
	interval time.Duration
	base     clock.Mono
	n        uint64 // how many bases there were: 0 until the first job or person's run
	first    sched.Start
	boot     string
	due      clock.Mono
	dueKnown bool
	synced   bool // the clock's sync state at the last evaluation

	lastRunTS  int64 // wall ms of the last scheduled job's start; 0: none yet
	last       string
	lastReason string
	lastAt     clock.Mono
	runs       uint64
	held       sched.Hold // the hold of the newest evaluation ("" after a job)
	skips      [sched.NHolds]uint64
	noted      [sched.NHolds]clock.Mono // when each hold last wrote a row
}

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
func (r *Runner) startFacts() (sched.Start, string) {
	var s sched.Start
	b, ok := r.o.Clock.Boot()
	if !ok {
		return s, ""
	}
	s.Fresh = b.Ms >= 0 && b.Ms < sched.FreshBoot.Milliseconds()
	ts, known := r.o.Store.LastRun()
	if wall := r.o.Clock.Wall().UnixMilli(); known && r.synced() && ts <= wall {
		s.AgeKnown, s.Age = true, time.Duration(wall-ts)*time.Millisecond
	}
	return s, b.Boot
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
	synced := r.synced()
	now := r.o.Clock.Mono()
	due, armed := r.arm(c, synced)
	retry := sched.Retry(c.Interval)
	if !armed {
		return retry
	}
	if now.Before(due) {
		return min(due.Sub(now), retry)
	}
	held, waiting := r.lock.state()
	in := sched.Inputs{Line: r.line(), Busy: held != 0 || waiting > 0, Synced: synced}
	if c.Quiet.Set && synced {
		in.Minute = sched.MinuteOf(r.localWall())
	}
	if h := sched.Judge(c, in); h != sched.HoldNone {
		r.hold(h, now)
		return retry
	}
	if !r.scheduled(c, now) {
		r.hold(sched.HoldBusy, now)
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
// starts nothing.
func (r *Runner) arm(c sched.Config, synced bool) (due clock.Mono, armed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
	s.state, s.key, s.interval, s.synced = c.State, c.Key, c.Interval, synced
	if c.State != sched.StateWaiting || r.closed {
		s.dueKnown = false
		return clock.Mono{}, false
	}
	s.due, s.dueKnown = s.base.Add(r.waitLocked(c)), true
	return s.due, true
}

// waitLocked is the wait from the base to the due time: the first wait of a start, else the
// interval, each with its jitter; Options.FirstDelay replaces the first wait whole.
func (r *Runner) waitLocked(c sched.Config) time.Duration {
	s := &r.sched
	if s.n == 0 {
		if r.o.FirstDelay > 0 {
			return r.o.FirstDelay
		}
		return sched.FirstWait(c.Interval, s.first) + sched.Jitter(s.boot, 0, c.Interval, c.JitterPct)
	}
	return c.Interval + sched.Jitter(s.boot, s.n, c.Interval, c.JitterPct)
}

// rebase makes at the base of the next due time when it is later than the base (a job's start,
// or a person's engine run: brief M-04b R12).
func (r *Runner) rebase(at clock.Mono) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if at.After(r.sched.base) {
		r.sched.base = at
		r.sched.n++
	}
}

// hold books a due start that was held back (brief M-04b R5, R6, R9, R16): its counter, the
// status's last outcome, one log line when the reason changes, and for the line's holds and
// busy a skipped row, at most one per reason in capNoteEvery. It is never a result: the last
// result of the status stays.
func (r *Runner) hold(h sched.Hold, now clock.Mono) {
	i := holdIndex(h)
	r.mu.Lock()
	s := &r.sched
	s.skips[i]++
	s.last, s.lastReason, s.lastAt = schedHeld, string(h), now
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

// scheduled runs one scheduled job on the schedule's goroutine. It reports false when the lock
// was taken by a person's job since the evaluation (the start is then held as busy).
func (r *Runner) scheduled(c sched.Config, now clock.Mono) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return true
	}
	j := r.newJobLocked(budget.OriginScheduled)
	if !r.lock.tryAcquire(j.id) {
		r.dropJobLocked(j)
		r.mu.Unlock()
		return false
	}
	s := &r.sched
	s.base, s.runs, s.held, s.dueKnown = now, s.runs+1, sched.HoldNone, false
	s.n++
	s.state, s.lastRunTS = sched.StateRunning, 0
	if s.synced { // a wall time is kept only from a clock that is set
		s.lastRunTS = r.o.Clock.Wall().UnixMilli()
	}
	r.mu.Unlock()
	func() {
		defer r.lock.release(j.id)
		defer r.recoverJob(j)
		r.execute(j)
	}()
	r.ran(j, c)
	return true
}

// ran books a finished scheduled job: its outcome, and a base moved on by whole intervals when
// the job ran past its next due time (a start that came due while the job ran is dropped).
func (r *Runner) ran(j *job, c sched.Config) {
	now := r.o.Clock.Mono()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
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
func (r *Runner) execute(j *job) {
	r.setRunning(j)
	conf := r.o.Settings()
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
