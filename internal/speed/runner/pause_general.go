//go:build !router

package runner

import (
	"errors"
	"slices"
	"time"

	"nmb/internal/clock"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The refusal pause and attempt record of the general build's engines (D-09, CR-2 of brief
// M-10; Python anti_ban.py@ad3758c): every start of an engine of the set is recorded before it
// runs; a run the service refused (Result.Refused) pauses that engine for its Retry-After as
// given (no upper cut) or, without one, 30 min doubling per refusal in a row up to 4 h. While
// paused no trigger starts the engine (a person's test included: one skipped row with the
// reason). An engine with a minimum interval (Ookla's hourly rule) is not started by a run a
// person did not start until that interval since its last attempt is over. The record is kept
// across restarts through PauseStore. Times are on boot time (CLOCK_BOOTTIME, clock.Boot) within
// one boot, so a wall clock set back or forward changes nothing; across a reboot the persisted
// wall-clock time is the fallback (CR-2).

// Reasons of a start the pause or the interval held back.
const (
	ReasonEnginePaused   speed.Reason = "engine_paused"
	ReasonEngineInterval speed.Reason = "engine_interval"
)

// Pause lengths without a Retry-After (Python anti_ban.py: 30 min doubling, at most 4 h).
const (
	pauseBase = 30 * time.Minute
	pauseMax  = 4 * time.Hour
)

// PauseRecord is one engine's attempts and pause.
type PauseRecord struct {
	LastAttemptMs     int64  `json:"last_attempt_ms"` // wall clock: the fallback after a reboot
	LastAttemptBoot   string `json:"last_attempt_boot,omitempty"`
	LastAttemptBootMs int64  `json:"last_attempt_boot_ms,omitempty"`
	Attempts          uint64 `json:"attempts"`
	Refusals          int    `json:"refusals"`       // refusals in a row
	PauseUntilMs      int64  `json:"pause_until_ms"` // wall clock: the fallback after a reboot
	PauseBoot         string `json:"pause_boot,omitempty"`
	PauseUntilBootMs  int64  `json:"pause_until_boot_ms,omitempty"`
}

// PauseStore keeps the records across restarts (the daemon's state folder). A Load that fails
// is no record; a Save that fails keeps the record in memory for this run of the daemon.
type PauseStore interface {
	Load(code string) (PauseRecord, bool)
	Save(code string, p PauseRecord) error
}

// nextPause is the pause after the n-th refusal in a row (n >= 1).
func nextPause(n int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	d := pauseBase
	for i := 1; i < n && d < pauseMax; i++ {
		d *= 2
	}
	return min(d, pauseMax)
}

// Attempt is the record after a start now.
func (p PauseRecord) Attempt(c clock.Clock) PauseRecord {
	p.LastAttemptMs = c.Wall().UnixMilli()
	p.LastAttemptBoot, p.LastAttemptBootMs = "", 0
	if b, ok := c.Boot(); ok && b.Boot != "" {
		p.LastAttemptBoot, p.LastAttemptBootMs = b.Boot, b.Ms
	}
	p.Attempts++
	return p
}

// Refused is the record after a refusal now: Retry-After as given, else the doubling pause.
func (p PauseRecord) Refused(c clock.Clock, retryAfter time.Duration) PauseRecord {
	p.Refusals++
	d := nextPause(p.Refusals, retryAfter)
	p.PauseUntilMs = c.Wall().Add(d).UnixMilli()
	p.PauseBoot, p.PauseUntilBootMs = "", 0
	if b, ok := c.Boot(); ok && b.Boot != "" {
		p.PauseBoot, p.PauseUntilBootMs = b.Boot, b.Ms+d.Milliseconds()
	}
	return p
}

// PausedAt says whether the engine is paused now: on boot time within the boot the pause was
// set in, else on the persisted wall-clock end.
func (p PauseRecord) PausedAt(c clock.Clock) bool {
	if b, ok := c.Boot(); ok && p.PauseBoot != "" && b.Boot == p.PauseBoot {
		return b.Ms < p.PauseUntilBootMs
	}
	return c.Wall().UnixMilli() < p.PauseUntilMs
}

// SinceAttempt is the time since the last attempt, on boot time within its boot.
func (p PauseRecord) SinceAttempt(c clock.Clock) time.Duration {
	if b, ok := c.Boot(); ok && p.LastAttemptBoot != "" {
		if age, ok := clock.Age(clock.BootStamp{Boot: p.LastAttemptBoot, Ms: p.LastAttemptBootMs}, b); ok {
			return age
		}
	}
	return time.Duration(c.Wall().UnixMilli()-p.LastAttemptMs) * time.Millisecond
}

// pauseOf is the engine's record: memory first, then the store.
func (r *Runner) pauseOf(code string) PauseRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.gen.pauses[code]; ok {
		return p
	}
	var p PauseRecord
	if r.o.Pauses != nil {
		if got, ok := r.o.Pauses.Load(code); ok {
			p = got
		}
	}
	if r.gen.pauses == nil {
		r.gen.pauses = map[string]PauseRecord{}
	}
	r.gen.pauses[code] = p
	return p
}

func (r *Runner) setPause(code string, p PauseRecord) {
	r.mu.Lock()
	if r.gen.pauses == nil {
		r.gen.pauses = map[string]PauseRecord{}
	}
	r.gen.pauses[code] = p
	r.mu.Unlock()
	if r.o.Pauses != nil {
		_ = r.o.Pauses.Save(code, p) // memory still holds it
	}
}

// held is why the engine may not start now, or "".
func (r *Runner) held(j *job, m EngineMaker, conf speedconf.Settings) speed.Reason {
	p := r.pauseOf(m.Code)
	if p.PausedAt(r.o.Clock) {
		return ReasonEnginePaused
	}
	if j.origin == budget.OriginPerson || m.MinInterval == nil || p.Attempts == 0 {
		return ""
	}
	if iv := m.MinInterval(conf); iv > 0 && p.SinceAttempt(r.o.Clock) < iv {
		return ReasonEngineInterval
	}
	return ""
}

// attempt records a start before the engine runs.
func (r *Runner) attempt(code string) {
	r.setPause(code, r.pauseOf(code).Attempt(r.o.Clock))
}

// settle records the run's outcome: a refusal starts or doubles the pause, a run that was not
// refused ends the series.
func (r *Runner) settle(code string, res speed.Result, ran bool) {
	p := r.pauseOf(code)
	switch {
	case res.Refused != nil:
		p = p.Refused(r.o.Clock, res.Refused.RetryAfter)
		r.logq.add(logLine{level: levelWarn, event: "speed_engine_paused", values: []kv{{"engine", code}}})
	case ran:
		p.Refusals = 0
	default:
		return
	}
	r.setPause(code, p)
}

// EnginePause is an engine of the set in a refusal pause: the wall-clock time the pause ends
// (Unix ms) and why (always server_refused: only a refusal starts a pause). The speed page and
// the bot show it as "paused until HH:MM (server refused)".
type EnginePause struct {
	Engine  string       `json:"engine"`
	UntilMs int64        `json:"until_ms"`
	Reason  speed.Reason `json:"reason"`
	LeftMs  int64        `json:"left_ms"` // the pause left when listed, on boot time within its boot
}

// Paused lists the engines of the set paused now, in run order. Within the boot the pause was
// set in, its end is now plus the boot time left, so a wall clock set since does not move it.
func (r *Runner) Paused() []EnginePause {
	out := []EnginePause{}
	for _, m := range r.o.Engines {
		p := r.pauseOf(m.Code)
		if !p.PausedAt(r.o.Clock) {
			continue
		}
		now := r.o.Clock.Wall().UnixMilli()
		until := p.PauseUntilMs
		if b, ok := r.o.Clock.Boot(); ok && p.PauseBoot != "" && b.Boot == p.PauseBoot {
			until = now + p.PauseUntilBootMs - b.Ms
		}
		out = append(out, EnginePause{Engine: m.Code, UntilMs: until, Reason: speed.ReasonServerRefused, LeftMs: until - now})
	}
	return out
}

// ClearAll is ClearPause's engine for every engine of the set.
const ClearAll = "all"

// ErrNotInSet is a ClearPause of an engine that is not of the build's set.
var ErrNotInSet = errors.New("speed runner: engine not in the set")

// ClearPause ends the refusal pause of one engine of the set, or of all with ClearAll (Python
// anti_ban.clear_quarantine, /api/speed/anti-ban/clear). The refusals in a row restart from
// zero; the attempt record stays, so a minimum interval (Ookla's hourly rule) still holds. It
// returns the engines whose pause it ended, in run order.
func (r *Runner) ClearPause(engine string) ([]string, error) {
	if engine != ClearAll && !slices.ContainsFunc(r.o.Engines, func(m EngineMaker) bool { return m.Code == engine }) {
		return nil, ErrNotInSet
	}
	out := []string{}
	for _, m := range r.o.Engines {
		if engine != ClearAll && m.Code != engine {
			continue
		}
		p := r.pauseOf(m.Code)
		if !p.PausedAt(r.o.Clock) && p.Refusals == 0 {
			continue
		}
		was := p.PausedAt(r.o.Clock)
		p.Refusals, p.PauseUntilMs, p.PauseBoot, p.PauseUntilBootMs = 0, 0, "", 0
		r.setPause(m.Code, p)
		if was {
			out = append(out, m.Code)
		}
	}
	return out, nil
}

// pausedRow stores the skipped row of an engine in its refusal pause (M-10 D-09) but says
// not_run in the job's summary, the status and the log (LOGFIX): the engine was held back, the
// line was not busy.
func (r *Runner) pausedRow(j *job) { r.skipRowAs(j, "", ReasonEnginePaused, statusNotRun) }
