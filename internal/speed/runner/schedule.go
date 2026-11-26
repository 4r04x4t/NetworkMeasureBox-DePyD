package runner

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed/budget"
)

// schedState is what the status shows of the schedule.
type schedState struct {
	next      clock.Mono
	nextKnown bool
	interval  time.Duration
	lastRunTS int64 // wall ms of the last cycle's start; 0: none yet
}

// loop is the fixed-interval schedule (brief M-04a R3, D2): the first cycle FirstDelay after
// Start, then every interval from the last cycle's start, in monotonic time. A cycle that runs
// past its next start drops that start (M-04 3.2.2: a tick while the cycle runs is dropped).
// The interval is read from the settings after each cycle.
func (r *Runner) loop(t clock.Timer) {
	defer r.wg.Done()
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C():
		}
		start := r.o.Clock.Mono()
		r.scheduled()
		iv := intervalOf(r.o.Settings().Speedtest)
		next := start.Add(iv)
		now := r.o.Clock.Mono()
		for !now.Before(next) {
			next = next.Add(iv)
		}
		r.setNext(next, iv)
		t.Reset(next.Sub(now))
	}
}

func (r *Runner) setNext(next clock.Mono, iv time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sched.next, r.sched.nextKnown, r.sched.interval = next, true, iv
}

// scheduled is one scheduled cycle (brief M-04a R2, R5): no server, no row; the lock held by a
// person's job, one busy row; else the job runs here, on the schedule's goroutine.
func (r *Runner) scheduled() {
	r.mu.Lock()
	r.sched.lastRunTS = r.o.Clock.Wall().UnixMilli()
	if r.closed {
		r.mu.Unlock()
		return
	}
	j := r.newJobLocked(budget.OriginScheduled)
	r.mu.Unlock()
	defer r.recoverJob(j)
	if len(serversOf(r.o.Settings().Iperf)) == 0 {
		r.noRow(j, reasonNotConfigured, "")
		r.finish(j, outcomeSkipped, reasonNotConfigured)
		return
	}
	if !r.lock.tryAcquire(j.id) {
		r.notRun(j, reasonBusy)
		return
	}
	defer r.lock.release(j.id)
	r.execute(j)
}

// execute runs a job that holds the lock: each server in turn, with the settings of now
// (KF-0242); a server whose deadline would pass the cycle bound is not started, and a run ended
// by the job's context ends the job (M-04 3.1 point 4, 3.11).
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
		if aborted := r.runServer(j, s, plan, conf); aborted {
			break
		}
	}
	r.finish(j, "", "")
}
