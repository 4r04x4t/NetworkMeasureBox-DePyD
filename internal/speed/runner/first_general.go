//go:build !router

package runner

// restartFirst is the general build's restart rule (package SCHEDFIX): the first wait of every
// start counts from the store's newest run, not only after a fresh boot (the router's rule,
// startFacts). A restart by an install or an update must not push the schedule a whole interval
// out; Python ran an overdue job soon after its start. It looks once, at the first evaluation
// with a synced clock before any job: what is left of the interval from that moment, at least
// min(interval, sched.FreshBoot), as the router does after a fresh boot.
func (r *Runner) restartFirst() {
	if !r.synced() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.sched
	if r.gen.restarted || s.n != 0 {
		return
	}
	r.gen.restarted = true
	if s.first.Fresh && s.first.AgeKnown {
		return // the fresh boot's rule already holds it
	}
	if known, age := r.lastRunAge(); known {
		s.first.Fresh, s.first.AgeKnown, s.first.Age = true, true, age
		s.firstFrom = r.o.Clock.Mono().Sub(s.base)
		s.firstDone = true
	}
}

// restartAge: the general build counts the first wait from the newest run after every start.
const restartAge = true
