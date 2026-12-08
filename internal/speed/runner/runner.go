// Package runner is the router's speed-test runner (package M-04a, brief M-04a; a subset of M-04
// 3.1, 3.3-3.6, 3.10, 3.11, 3.13): one speed engine run against the configured servers on a
// schedule (schedule.go, package M-04b) and when a person asks, one job at a time under the measurement lock, each run
// admitted against the data caps first (internal/speed/budget), counted after it through the
// store's usage counters on the link it used, and stored as one row of the result store. Cancel
// is the context's. Nothing here schedules by cron, gates on traffic, records the setup, grades
// bufferbloat or writes events: those columns stay NULL (brief M-04a R14).
package runner

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speedstore"
)

// Store is what the runner needs of the result store (internal/speedstore.Store).
type Store interface {
	Append(row speedstore.Row) (int64, error)
	AddUsage(link string, bytes int64) error
	UsageView() (speedstore.Usage, speedstore.UsageTrust)
	// LastRun is the time of the newest row that is not skipped (brief M-04b R11).
	LastRun() (ts int64, ok bool)
}

// Links are the facts of the box's links the runner reads (brief M-04a D5, D6).
type Links interface {
	// Route is the link of the default route of family 4 or 6.
	Route(family int) (string, error)
	// Facts is the link's class for the data cap and whether it is metered.
	Facts(link string) (budget.Facts, error)
	// Bytes is the link's rx+tx byte counter.
	Bytes(link string) (uint64, error)
}

// ResolveFunc looks a server name up (netx.Resolver.Lookup); nil: names are not resolved.
type ResolveFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// Options is everything a Runner uses.
type Options struct {
	Clock  clock.Clock
	Engine speed.Engine
	// GeneralOptions are the general build's engine set (package M-04c); empty on the router.
	GeneralOptions
	EngineVersion string // the engine's record version (engine_version)
	NMBVersion    string // the build's version text; "": NULL
	Store         Store
	Settings      func() speedconf.Settings
	Links         Links
	Dial          speed.DialFunc // the unbound dialer (netx.Dialer{}.DialContext)
	Resolve       ResolveFunc
	// Line is the outage engine's line state (up, losing, down, unknown); nil: not known, which
	// holds every scheduled start back (brief M-04b R5).
	Line func() string
	// Synced is the kernel's clock-sync state (a state not known is not synced); nil: a clock
	// that keeps time. Only a quiet window and the shown timestamps need it (brief M-04b R9).
	Synced func() (synced, known bool)
	// FirstDelay replaces the wait from Start to the first due time (brief M-04b D8): the tests'
	// seam; the router profile leaves it 0 (one full interval, or the rule of R11).
	FirstDelay time.Duration
	// StopWait bounds how long Close waits for the running job's last row (0: 1.5 s).
	StopWait time.Duration
	// Setup reads how the box is connected (package SETUPCOL): its mode and the kind and ISP
	// path of a link ("": the default route's); nil: the setup columns stay NULL.
	Setup func(link string) Setup
}

// Errors of Submit.
var (
	ErrNotConfigured = errors.New("runner: no iPerf3 server is configured")
	ErrQueueFull     = errQueueFull
	ErrClosed        = errors.New("runner: stopped")
)

// defaultStopWait bounds the stop (the daemon's own bound is 2 s, ujail kills after 5 s).
const defaultStopWait = 1500 * time.Millisecond

// keptJobs is how many finished jobs speed.job can still answer for.
const keptJobs = 8

// Runner runs the jobs. Its methods may be called from several goroutines.
type Runner struct {
	o    Options
	gen  generalState
	lock lock
	logq logQueue

	ctx    context.Context
	cancel context.CancelCauseFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	started  bool
	closed   bool
	nextID   int64
	jobs     []*job
	sched    schedState
	last     lastResult
	capNotes map[string]clock.Mono
}

// New checks the options and makes a runner; Start starts its schedule.
func New(o Options) (*Runner, error) {
	if o.Clock == nil || !o.hasEngine() || o.Store == nil || o.Settings == nil || o.Links == nil || o.Dial == nil {
		return nil, errors.New("runner: missing dependency")
	}
	if o.StopWait <= 0 {
		o.StopWait = defaultStopWait
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	return &Runner{o: o, ctx: ctx, cancel: cancel, capNotes: map[string]clock.Mono{}}, nil
}

// Start starts the schedule once; a second call does nothing (one schedule per runner, KF-0234).
// The first due time counts from here (brief M-04b R11).
func (r *Runner) Start() {
	wait, ok := r.begin()
	if !ok {
		return
	}
	t := r.o.Clock.NewTimer(wait)
	r.wg.Add(1)
	go r.loop(t)
}

// begin makes the schedule's first evaluation, on the caller's goroutine: the due time counts
// from here whatever the clock does before the loop's goroutine runs (M-04a notes I10). Nothing
// is due at a start. It reports false when the schedule was begun before or the runner is closed.
func (r *Runner) begin() (time.Duration, bool) {
	r.mu.Lock()
	if r.started || r.closed {
		r.mu.Unlock()
		return 0, false
	}
	r.started = true
	r.sched.base = r.o.Clock.Mono()
	r.sched.first, r.sched.boot, r.sched.firstDone = r.startFacts()
	r.mu.Unlock()
	return r.evaluate(), true
}

// Close stops the schedule, cancels every job with the cause shutdown and waits at most StopWait
// for their last rows (brief M-04a R6).
func (r *Runner) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.cancel(causeShutdown)
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	t := r.o.Clock.NewTimer(r.o.StopWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C():
		r.logq.add(logLine{level: levelWarn, event: "speed_stop_timeout"})
	}
}

// Submit is a person's run (speed.run, brief M-04a R4): accepted once the lock or a queue place
// is taken, then run on its own goroutine. It returns the job's id and whether it waits.
func (r *Runner) Submit() (int64, bool, error) { return r.SubmitFrom(budget.OriginPerson) }

// SubmitFrom is Submit for a run of the given origin (package RT-WEB-2, brief D5): OriginWeb is
// queued and waited for like a person's job and is not held by the line state or the quiet
// window, its rows say trigger web, and it is admitted against the data caps. The lock or a queue
// place is taken before it returns (KF-0387). A scheduled origin is not taken here.
func (r *Runner) SubmitFrom(origin budget.Origin) (int64, bool, error) {
	if origin == budget.OriginScheduled {
		return 0, false, ErrClosed
	}
	if r.multi() {
		return r.submitSet(origin)
	}
	conf, probe := r.o.Settings(), &job{origin: origin}
	if len(r.personServers(probe, conf, serversOf(conf.Iperf))) == 0 && !r.extraFor(probe, conf) {
		return 0, false, ErrNotConfigured
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, false, ErrClosed
	}
	j := r.newJobLocked(origin)
	w, err := r.lock.enqueue(j.id)
	if err != nil {
		r.dropJobLocked(j)
		return 0, false, err
	}
	r.wg.Add(1)
	go r.person(j, w)
	return j.id, w != nil, nil
}

// person runs a person's job after its wait.
func (r *Runner) person(j *job, w *waiter) {
	defer r.wg.Done()
	defer r.recoverJob(j)
	if w != nil && !r.lock.wait(j.ctx, r.o.Clock, w) {
		r.notRun(j, waitReason(j.ctx))
		return
	}
	defer r.lock.release(j.id)
	r.execute(j, nil)
}

// waitReason is why a wait ended without the lock: the cause of a cancel, else the timeout.
func waitReason(ctx context.Context) speed.Reason {
	if ctx.Err() != nil {
		return causeOf(ctx)
	}
	return reasonBusy
}

// Stop cancels the job id (0: the running one and every waiting one) with the cause cancelled.
// It returns the ids it cancelled.
func (r *Runner) Stop(id int64) []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []int64
	for _, j := range r.jobs {
		if j.state == jobDone || id != 0 && j.id != id {
			continue
		}
		j.cancel(causeCancelled)
		out = append(out, j.id)
	}
	return out
}

// recoverJob ends a job whose run panicked (M-04 3.6.3): logged by code, the job is done, the
// runner goes on.
func (r *Runner) recoverJob(j *job) {
	if v := recover(); v != nil {
		r.logq.add(logLine{level: levelWarn, event: "speed_job_panic", values: []kv{{"job_id", j.id}}})
		r.finish(j, outcomeError, reasonEngineError)
	}
}
