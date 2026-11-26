package iperf3

import (
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
)

// cpuSaturated is the share of the usable CPUs above which a run is marked cpu_limited: the
// process could not have gone faster, so the rate may be the box's limit and not the line's
// (router addendum; capacity analysis 2026-11-23: about 60-100 Mbit/s on the 400 MHz router).
const cpuSaturated = 0.85

// cpuWatch is the process CPU time and the monotonic time at the start of a run.
type cpuWatch struct {
	deps  Deps
	clk   clock.Clock
	start clock.Mono
	cpu0  time.Duration
	known bool
}

func startCPU(deps Deps, clk clock.Clock) cpuWatch {
	cpu0, ok := deps.CPUTime()
	return cpuWatch{deps: deps, clk: clk, start: clk.Mono(), cpu0: cpu0, known: ok}
}

// stop is the CPU record of the run: the process CPU time it used, the elapsed time and whether
// the CPU was saturated. Unknown when either reading failed.
func (w cpuWatch) stop() speed.CPU {
	elapsed := w.clk.Mono().Sub(w.start)
	cpu1, ok := w.deps.CPUTime()
	if !w.known || !ok || cpu1 < w.cpu0 {
		return speed.CPU{}
	}
	used := cpu1 - w.cpu0
	c := speed.CPU{Known: true, Time: used, Elapsed: elapsed, CPUs: w.deps.CPUs}
	c.Limited = elapsed > 0 && float64(used) >= cpuSaturated*float64(elapsed)*float64(w.deps.CPUs)
	return c
}

// processCPUTime is the user and system time of the whole process (getrusage RUSAGE_SELF).
func processCPUTime() (time.Duration, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	tv := func(t syscall.Timeval) time.Duration {
		return time.Duration(t.Sec)*time.Second + time.Duration(t.Usec)*time.Microsecond
	}
	return tv(ru.Utime) + tv(ru.Stime), true
}
