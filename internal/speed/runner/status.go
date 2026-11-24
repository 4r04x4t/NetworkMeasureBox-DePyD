package runner

// Status is what the status record shows of the runner (brief M-04a R13; M-04 3.13): built from
// its state, reading it measures nothing and takes no lock but the runner's own.
type Status struct {
	Running     bool
	JobID       int64 // the running job (0: none)
	Waiting     int
	LastRunTS   int64 // the last scheduled cycle's start (wall ms); 0: none yet
	NextRunTS   int64 // the next scheduled cycle (wall ms); 0: not known
	IntervalS   int64
	Last        bool // a last result is known
	LastTS      int64
	LastStatus  string
	LastReason  string
	LastDown    *int64
	LastUp      *int64
	CPULimited  *bool
	BudgetAfter bool
}

// Status reads the runner's state.
func (r *Runner) Status() Status {
	held, waiting := r.lock.state()
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Running: held != 0, JobID: held, Waiting: waiting, LastRunTS: r.sched.lastRunTS,
		IntervalS: int64(r.sched.interval.Seconds())}
	if r.sched.nextKnown && r.started && !r.closed {
		left := r.sched.next.Sub(r.o.Clock.Mono())
		st.NextRunTS = r.o.Clock.Wall().Add(max(left, 0)).UnixMilli()
	}
	if l := r.last; l.known {
		st.Last, st.LastTS, st.LastStatus, st.LastReason = true, l.ts, l.status, string(l.reason)
		st.LastDown, st.LastUp, st.CPULimited, st.BudgetAfter = l.down, l.up, l.cpuLimited, l.budgetAfter
	}
	return st
}
