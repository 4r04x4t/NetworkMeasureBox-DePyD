package runner

import (
	"time"

	"nmb/internal/speed/sched"
)

// Status is what the status record shows of the runner (brief M-04a R13, brief M-04b R13; M-04
// 3.13): built from its state, reading it measures nothing, reads no file and takes no lock but
// the runner's own.
type Status struct {
	Running     bool
	JobID       int64 // the running job (0: none)
	Waiting     int
	LastRunTS   int64 // the last scheduled job's start (wall ms); 0: none yet or the clock not synced
	NextRunTS   int64 // the next due time (wall ms); 0: not known or the clock not synced
	IntervalS   int64
	Last        bool // a last result is known
	LastTS      int64
	LastStatus  string
	LastReason  string
	LastDown    *int64
	LastUp      *int64
	CPULimited  *bool
	BudgetAfter bool
	// GeneralStatus are the general build's members (package M-04c); none on the router.
	GeneralStatus
	Sched SchedStatus
}

// SchedStatus is the schedule's part (brief M-04b R13): codes, counts and times from the
// monotonic clock.
type SchedStatus struct {
	// State is a sched.State* code; "" before Start and after Close.
	State string
	// Why the state is refused: Reason (config_invalid), Key (the refused key; "" for a line the
	// settings reader dropped), Issue (the reader's code) and Line (the file's line; 0: not known).
	Reason, Key, Issue string
	Line               int
	// NextIn is the time to the next evaluation that may start a test: the due time, or the next
	// try of a start that is held back; NextKnown false in every state but waiting.
	NextIn    time.Duration
	NextKnown bool
	// Last is the newest outcome: ok, error or skipped for a job, held for a start held back
	// (LastReason its code); LastAge how long ago; "" when nothing happened yet.
	Last, LastReason string
	LastAge          time.Duration
	Runs             uint64
	// Skips counts the held starts by reason, in the order of sched.Holds().
	Skips [sched.NHolds]uint64
}

// Status reads the runner's state.
func (r *Runner) Status() Status {
	held, waiting := r.lock.state()
	now, wall := r.o.Clock.Mono(), r.o.Clock.Wall()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
	st := Status{Running: held != 0, JobID: held, Waiting: waiting, IntervalS: int64(s.interval.Seconds())}
	if r.started && !r.closed {
		st.Sched = SchedStatus{State: s.state, Last: s.last, LastReason: s.lastReason, Runs: s.runs, Skips: s.skips}
		if s.state == sched.StateRefused {
			st.Sched.Reason, st.Sched.Key = sched.ReasonConfigInvalid, s.refused.Key
			st.Sched.Issue, st.Sched.Line = s.refused.Issue, s.refused.Line
		}
		if s.last != "" {
			st.Sched.LastAge = max(now.Sub(s.lastAt), 0)
		}
		if s.dueKnown && s.state == sched.StateWaiting {
			st.Sched.NextIn, st.Sched.NextKnown = max(s.due.Sub(now), 0), true
		}
	}
	if s.synced { // a wall time is shown only from a clock that is set
		st.LastRunTS = s.lastRunTS
		if st.Sched.NextKnown {
			st.NextRunTS = wall.Add(st.Sched.NextIn).UnixMilli()
		}
	}
	r.generalStatusLocked(&st)
	if l := r.last; l.known {
		st.Last, st.LastTS, st.LastStatus, st.LastReason = true, l.ts, l.status, string(l.reason)
		st.LastDown, st.LastUp, st.CPULimited, st.BudgetAfter = l.down, l.up, l.cpuLimited, l.budgetAfter
	}
	return st
}
