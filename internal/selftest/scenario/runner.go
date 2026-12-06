package scenario

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Prefix marks the scenario's change ids (nmb-netd allows the long confirm time only for them).
const Prefix = "selftest-"

// Phases of a run.
const (
	PhaseIdle      = "idle"
	PhaseRunning   = "running"
	PhaseWaiting   = "waiting" // for the person's answer
	PhaseRestoring = "restoring"
	PhaseDone      = "done"
)

// Answers of the person.
const (
	AnswerDone   = "done"
	AnswerFailed = "failed"
	AnswerSkip   = "skip"
)

// Errors of the verbs.
var (
	ErrBusy       = errors.New("a scenario is running")
	ErrUnknown    = errors.New("unknown scenario")
	ErrNotWaiting = errors.New("no step waits for an answer")
	ErrNotRunning = errors.New("no scenario is running")
	ErrAnswer     = errors.New("answer is done, failed or skip")
)

// Env is nmb-netd as the runner uses it.
type Env interface {
	Look(ctx context.Context) (Look, error)
	// Set is net.set with the confirm time d; code is nmb-netd's refusal ("" applied).
	Set(ctx context.Context, id string, values map[string]string, d time.Duration) (code string, err error)
	Revert(ctx context.Context, id string) error
	// Harmless are values equal to the running ones (the watchdog test changes nothing).
	Harmless(ctx context.Context) (map[string]string, error)
}

// Result is one recorded check.
type Result struct {
	Step    string `json:"step"`
	Check   string `json:"check"`
	Key     string `json:"key,omitempty"` // a preflight check's text key
	Verdict string `json:"verdict"`
	Detail  string `json:"detail,omitempty"`
}

// State is a run as the page and the CLI show it.
type State struct {
	Phase     string   `json:"phase"`
	Scenario  string   `json:"scenario,omitempty"`
	Step      string   `json:"step,omitempty"`
	Key       string   `json:"key,omitempty"` // the instruction's text key
	Say       string   `json:"say,omitempty"`
	ChangeID  string   `json:"change_id,omitempty"`
	RestoreBy int64    `json:"restore_by,omitempty"` // unix s: nmb-netd's own restore at the latest
	Started   int64    `json:"started,omitempty"`
	Ended     int64    `json:"ended,omitempty"`
	Results   []Result `json:"results"`
}

// Runner runs one scenario at a time in nmbd, apart from any web request or SSH session.
type Runner struct {
	Env   Env
	Now   func() time.Time                           // the wall clock (internal/clock)
	Sleep func(ctx context.Context, d time.Duration) // the clock's sleep; returns early on ctx
	NewID func() (string, error)
	Logf  func(format string, a ...any)
	// Every is the poll interval (2 s); PersonLimit bounds a wait for an answer (15 min).
	Every, PersonLimit time.Duration

	mu     sync.Mutex
	st     State
	answer chan string
	stop   context.CancelFunc
	done   chan struct{}
}

// Status is the current or last run.
func (r *Runner) Status() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.st
	st.Results = append([]Result{}, r.st.Results...)
	if st.Phase == "" {
		st.Phase = PhaseIdle
	}
	return st
}

// Plan is the dry run: the scenario and its preflight over the running state; nothing changes.
func (r *Runner) Plan(ctx context.Context, id string) (Scenario, []Result, error) {
	sc, ok := Find(id)
	if !ok {
		return sc, nil, ErrUnknown
	}
	l, err := r.Env.Look(ctx)
	if err != nil {
		return sc, nil, err
	}
	return sc, checks("preflight", sc.Preflight, l), nil
}

// Start checks the preflight and starts the run in its own goroutine.
func (r *Runner) Start(ctx context.Context, id string) (State, error) {
	sc, pre, err := r.Plan(ctx, id)
	if err != nil {
		return State{}, err
	}
	cid, err := r.NewID()
	if err != nil {
		return State{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		return State{}, ErrBusy
	}
	r.st = State{Phase: PhaseRunning, Scenario: id, ChangeID: Prefix + cid, Started: r.Now().Unix(), Results: pre}
	if failed(pre) {
		r.st.Phase, r.st.Ended = PhaseDone, r.st.Started
		return r.st, nil
	}
	run, stop := context.WithCancel(context.Background()) // not the request's: it outlives the page
	r.stop, r.done, r.answer = stop, make(chan struct{}), make(chan string, 1)
	go r.run(run, sc, r.st.ChangeID, r.done)
	return r.st, nil
}

// Answer is the person's answer to the waiting step.
func (r *Runner) Answer(a string) error {
	if a != AnswerDone && a != AnswerFailed && a != AnswerSkip {
		return ErrAnswer
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.Phase != PhaseWaiting {
		return ErrNotWaiting
	}
	select {
	case r.answer <- a:
	default:
	}
	return nil
}

// Abort ends the run; the restore still runs.
func (r *Runner) Abort() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done == nil {
		return ErrNotRunning
	}
	r.stop()
	return nil
}

// Wait waits for the run's end (tests, shutdown).
func (r *Runner) Wait() {
	r.mu.Lock()
	d := r.done
	r.mu.Unlock()
	if d != nil {
		<-d
	}
}

// Recover puts back a scenario change left by an nmbd that stopped during a run.
func (r *Runner) Recover(ctx context.Context) {
	l, err := r.Env.Look(ctx)
	if err == nil && strings.HasPrefix(l.Pending, Prefix) {
		r.logf("selftest: reverting %s left by an earlier run", l.Pending)
		_ = r.Env.Revert(ctx, l.Pending)
	}
}

func (r *Runner) run(ctx context.Context, sc Scenario, id string, done chan struct{}) {
	defer close(done)
	before, _ := r.Env.Look(ctx)
	if r.arm(ctx, sc, id) {
		for _, s := range sc.Steps {
			if ctx.Err() != nil {
				r.add(Result{Step: s.ID, Check: "run", Verdict: Skip, Detail: "aborted"})
				continue
			}
			r.step(ctx, s)
		}
	}
	r.restore(sc, id, before)
	r.mu.Lock()
	r.st.Phase, r.st.Step, r.st.Key, r.st.Say, r.st.Ended = PhaseDone, "", "", "", r.Now().Unix()
	r.done, r.stop = nil, nil
	r.mu.Unlock()
}

// arm makes the scenario's change: nmb-netd restores it after Watchdog whatever happens.
func (r *Runner) arm(ctx context.Context, sc Scenario, id string) bool {
	code, err := r.Env.Set(ctx, id, sc.Change, Watchdog)
	ok := err == nil && code == ""
	res := Result{Step: "change", Check: "timed change with the 45-minute restore", Verdict: Pass, Detail: fmt.Sprint(sc.Change)}
	if !ok {
		res.Verdict, res.Detail = Fail, refusal(code, err)
	}
	r.add(res)
	if ok {
		r.mu.Lock()
		r.st.RestoreBy = r.Now().Add(Watchdog).Unix()
		r.mu.Unlock()
		r.logf("selftest: %s armed (%s), restore by nmb-netd within %s", sc.ID, id, Watchdog)
	}
	return ok
}

func (r *Runner) step(ctx context.Context, s Step) {
	r.show(s, PhaseRunning)
	if s.Person {
		r.show(s, PhaseWaiting)
		a := r.wait(ctx)
		r.show(s, PhaseRunning)
		switch a {
		case AnswerSkip:
			r.add(Result{Step: s.ID, Check: "step", Verdict: Skip, Detail: "skipped by the person"})
			return
		case AnswerFailed:
			r.add(Result{Step: s.ID, Check: "person's verdict", Verdict: Fail})
			return
		case "":
			r.add(Result{Step: s.ID, Check: "person's answer", Verdict: Fail, Detail: "no answer"})
			return
		}
		if s.Until == nil {
			r.add(Result{Step: s.ID, Check: "person's verdict", Verdict: Pass})
		}
	}
	if s.Until != nil {
		r.add(r.until(ctx, s))
	}
	if l, err := r.Env.Look(ctx); err == nil {
		r.add(checks(s.ID, s.Checks, l)...)
	}
}

// wait is the person's answer, "" on abort or after PersonLimit.
func (r *Runner) wait(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, r.personLimit())
	defer cancel()
	select {
	case a := <-r.answer:
		return a
	case <-ctx.Done():
		return ""
	}
}

// until polls the step's condition (or holds it) up to its limit.
func (r *Runner) until(ctx context.Context, s Step) Result {
	t0 := r.Now()
	res := Result{Step: s.ID, Check: s.Until.Name}
	for {
		l, err := r.Env.Look(ctx)
		ok := err == nil && s.Until.OK(l)
		took := r.Now().Sub(t0)
		switch {
		case s.Hold && !ok:
			res.Verdict, res.Detail = Fail, fmt.Sprintf("changed after %.0f s (mode %s)", took.Seconds(), l.Mode)
			return res
		case s.Hold && took >= s.Limit, !s.Hold && ok:
			res.Verdict, res.Detail = Pass, fmt.Sprintf("after %.0f s", took.Seconds())
			return res
		case took >= s.Limit || ctx.Err() != nil:
			res.Verdict, res.Detail = Fail, fmt.Sprintf("not within %.0f s (mode %s)", s.Limit.Seconds(), l.Mode)
			return res
		}
		r.Sleep(ctx, r.every())
	}
}

// restore reverts the change and waits for the mode from before; it runs also after an abort.
func (r *Runner) restore(sc Scenario, id string, before Look) {
	r.mu.Lock()
	r.st.Phase, r.st.Step, r.st.Key, r.st.Say = PhaseRestoring, "restore", "selftest.say_restore", "Putting the settings back."
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := r.Env.Revert(ctx, id); err != nil {
		l, lerr := r.Env.Look(ctx)
		if lerr != nil || l.Pending == id { // still pending: nmb-netd's own restore stays armed
			r.add(Result{Step: "restore", Check: "change reverted", Verdict: Fail, Detail: err.Error() + "; nmb-netd restores within 45 min"})
			return
		}
	}
	want := before.Mode
	if want == "" {
		want = "standalone"
	}
	c := &Check{Name: "back in " + want + " mode", OK: func(l Look) bool { return l.Mode == want && (l.Online || !before.Online) }}
	r.add(r.until(ctx, Step{ID: "restore", Until: c, Limit: 2 * time.Minute}))
	r.logf("selftest: %s restored", sc.ID)
}

// WatchdogTest arms and disarms nmb-netd's timed change with the running values: nothing changes.
func (r *Runner) WatchdogTest(ctx context.Context) []Result {
	r.mu.Lock()
	busy := r.done != nil
	r.mu.Unlock()
	if busy {
		return []Result{{Step: "watchdog", Check: "idle", Verdict: Fail, Detail: ErrBusy.Error()}}
	}
	v, err := r.Env.Harmless(ctx)
	cid, ierr := r.NewID()
	if err = errors.Join(err, ierr); err != nil {
		return []Result{{Step: "watchdog", Check: "running values", Verdict: Fail, Detail: err.Error()}}
	}
	id := Prefix + "wd-" + cid
	code, err := r.Env.Set(ctx, id, v, Watchdog)
	if err != nil || code != "" {
		return []Result{{Step: "watchdog", Check: "arm", Verdict: Fail, Detail: refusal(code, err)}}
	}
	out := []Result{{Step: "watchdog", Check: "arm (45 min)", Verdict: Pass, Detail: id}}
	l, err := r.Env.Look(ctx)
	out = append(out, verdict("watchdog", "nmb-netd holds the timed change", err == nil && l.Pending == id, l.Pending))
	err = r.Env.Revert(ctx, id)
	l, lerr := r.Env.Look(ctx)
	return append(out, verdict("watchdog", "disarm", err == nil && lerr == nil && l.Pending == "", refusal("", err)))
}

func (r *Runner) show(s Step, phase string) {
	r.mu.Lock()
	r.st.Phase, r.st.Step, r.st.Key, r.st.Say = phase, s.ID, s.Key, s.Say
	r.mu.Unlock()
	if phase == PhaseWaiting {
		r.logf("selftest: [%s] >>> %s", s.ID, s.Say)
	}
}

func (r *Runner) add(res ...Result) {
	r.mu.Lock()
	r.st.Results = append(r.st.Results, res...)
	r.mu.Unlock()
	for _, x := range res {
		r.logf("selftest: [%s] %s: %s %s", x.Step, x.Check, x.Verdict, x.Detail)
	}
}

func (r *Runner) logf(f string, a ...any) {
	if r.Logf != nil {
		r.Logf(f, a...)
	}
}

func (r *Runner) every() time.Duration {
	if r.Every > 0 {
		return r.Every
	}
	return 2 * time.Second
}

func (r *Runner) personLimit() time.Duration {
	if r.PersonLimit > 0 {
		return r.PersonLimit
	}
	return 15 * time.Minute
}

func checks(step string, cs []Check, l Look) []Result {
	out := make([]Result, 0, len(cs))
	for _, c := range cs {
		v := Pass
		if !c.OK(l) {
			v = Fail
			if c.Else != "" {
				v = c.Else
			}
		}
		out = append(out, Result{Step: step, Check: c.Name, Key: c.Key, Verdict: v})
	}
	return out
}

func verdict(step, check string, ok bool, detail string) Result {
	if ok {
		return Result{Step: step, Check: check, Verdict: Pass, Detail: detail}
	}
	return Result{Step: step, Check: check, Verdict: Fail, Detail: detail}
}

func failed(rs []Result) bool {
	for _, x := range rs {
		if x.Verdict == Fail {
			return true
		}
	}
	return false
}

func refusal(code string, err error) string {
	if err != nil {
		return err.Error()
	}
	return code
}
