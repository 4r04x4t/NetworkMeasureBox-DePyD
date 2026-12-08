//go:build router

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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

// GeneralOptions are the router's: one HTTP engine beside iPerf3 (LibreSpeed over plain HTTP,
// package RTPARITY); nil: iPerf3 only.
type GeneralOptions struct {
	HTTP *EngineMaker
	// Settle runs before LibreSpeed in a person's job (RTFIX3): it gives memory back and waits,
	// bounded by ctx and its own cap, for MemAvailable; nil: no wait.
	Settle func(context.Context)
}

// GeneralStatus are the general build's status members; none on the router.
type GeneralStatus struct{}

type generalState struct{}

// jobGeneral is the engine of the row being run: "" is iPerf3.
type jobGeneral struct{ current, version string }

// hasEngine: the runner needs its one engine.
func (o *Options) hasEngine() bool { return o.Engine != nil || o.HTTP != nil }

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
func (r *Runner) codeOf(j *job) string {
	if j.gen.current != "" {
		return j.gen.current
	}
	return engineCode
}

// versionOf is the engine version of a row of the job.
func (r *Runner) versionOf(j *job) string {
	if j.gen.current != "" {
		return j.gen.version
	}
	return r.o.EngineVersion
}

// keepRow: a scheduled iPerf3 run's busy or unreachable server writes no row (statusOf).
func (r *Runner) keepRow(*job) bool { return false }

// routeOf is the link of the default route of the family: the router's runs are not bound.
func (r *Runner) routeOf(family int) (string, error) { return r.o.Links.Route(family) }

// runDial is the unbound dialer on the router; a name (LibreSpeed's servers) is resolved first
// through Resolve, as an iPerf3 server's name is (RTPARITY).
func (r *Runner) runDial() speed.DialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		a, reason := r.resolve(ctx, host)
		if reason != "" {
			return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New(string(reason))}
		}
		return r.o.Dial(ctx, network, net.JoinHostPort(a.String(), port))
	}
}

// rowExtras names the server of a further engine's row (its engine cleaned the texts) and
// keeps LibreSpeed's ping and jitter, which its record carries under the column names (RTDONE:
// row 100 had ping_us 16398 in raw_json and no ping in the row).
func (r *Runner) rowExtras(row *speedstore.Row, res speed.Result, _ *job) {
	var rec struct {
		PingUs   *int64 `json:"ping_us"`
		JitterUs *int64 `json:"jitter_us"`
	}
	if len(res.RawJSON) > 0 && json.Unmarshal(res.RawJSON, &rec) == nil {
		if rec.PingUs != nil && *rec.PingUs >= 0 {
			row.PingUs = rec.PingUs
		}
		if rec.JitterUs != nil && *rec.JitterUs >= 0 {
			row.JitterUs = rec.JitterUs
		}
	}
	if res.ServerName != "" {
		row.ServerName = ptr(res.ServerName)
	}
	if res.ServerLocation != "" {
		row.ServerLocation = ptr(res.ServerLocation)
	}
}

// generalStatusLocked adds nothing on the router.
func (r *Runner) generalStatusLocked(*Status) {}

// cronStep: the router's schedule runs its interval only.
func (r *Runner) cronStep(sched.Config, *speedconf.Settings, bool, clock.Mono) (time.Duration, bool) {
	return 0, false
}

// heavyBusy: the router has no other heavy job.
func (r *Runner) heavyBusy() bool { return false }
