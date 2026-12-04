//go:build router

package runner

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/sched"
	"nmb/internal/speedstore"
)

// The router build's side of the engine set (package M-04c, brief M-04c R13, section 11 S3):
// one engine, iPerf3. Every type here is empty and every hook is the router's own behaviour, so
// the router image keeps its size and gains no symbol.

// GeneralOptions are the general build's options; none on the router.
type GeneralOptions struct{}

// GeneralStatus are the general build's status members; none on the router.
type GeneralStatus struct{}

type generalState struct{}

type jobGeneral struct{}

// hasEngine: the runner needs its one engine.
func (o *Options) hasEngine() bool { return o.Engine != nil }

// generalConfig keeps the router's schedule: iPerf3's servers and interval (brief M-04b R1).
func (r *Runner) generalConfig(*sched.Config, *speedconf.Settings) {}

// multi: the router runs one engine.
func (r *Runner) multi() bool { return false }

// submitSet is never reached on the router (multi is false).
func (r *Runner) submitSet(budget.Origin) (int64, bool, error) { return 0, false, nil }

// executeSet: the router's job is the server loop of execute.
func (r *Runner) executeSet(*job, speedconf.Settings) bool { return false }

// emptyPlan: the router's due job always has its engine.
func (r *Runner) emptyPlan(*speedconf.Settings) bool { return false }

// codeOf is the engine code of a row of the job.
func (r *Runner) codeOf(*job) string { return engineCode }

// versionOf is the engine version of a row of the job.
func (r *Runner) versionOf(*job) string { return r.o.EngineVersion }

// keepRow: a scheduled iPerf3 run's busy or unreachable server writes no row (statusOf).
func (r *Runner) keepRow(*job) bool { return false }

// routeOf is the link of the default route of the family: the router's runs are not bound.
func (r *Runner) routeOf(family int) (string, error) { return r.o.Links.Route(family) }

// runDial is the unbound dialer on the router.
func (r *Runner) runDial() speed.DialFunc { return r.o.Dial }

// rowExtras adds nothing on the router.
func (r *Runner) rowExtras(*speedstore.Row, speed.Result, *job) {}

// generalStatusLocked adds nothing on the router.
func (r *Runner) generalStatusLocked(*Status) {}

// cronStep: the router's schedule runs its interval only.
func (r *Runner) cronStep(sched.Config, *speedconf.Settings, bool, clock.Mono) (time.Duration, bool) {
	return 0, false
}

// heavyBusy: the router has no other heavy job.
func (r *Runner) heavyBusy() bool { return false }
