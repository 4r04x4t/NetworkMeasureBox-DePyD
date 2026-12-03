//go:build !router

package runner

import (
	"time"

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
// across restarts through PauseStore; the times are wall-clock milliseconds, so a clock set
// back lengthens a pause, never shortens it.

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
	LastAttemptMs int64  `json:"last_attempt_ms"`
	Attempts      uint64 `json:"attempts"`
	Refusals      int    `json:"refusals"` // refusals in a row
	PauseUntilMs  int64  `json:"pause_until_ms"`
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

// Attempt is the record after a start at now.
func (p PauseRecord) Attempt(now time.Time) PauseRecord {
	p.LastAttemptMs = now.UnixMilli()
	p.Attempts++
	return p
}

// Refused is the record after a refusal at now: Retry-After as given, else the doubling pause.
func (p PauseRecord) Refused(now time.Time, retryAfter time.Duration) PauseRecord {
	p.Refusals++
	p.PauseUntilMs = now.Add(nextPause(p.Refusals, retryAfter)).UnixMilli()
	return p
}

// PausedAt says whether the engine is paused at now.
func (p PauseRecord) PausedAt(now time.Time) bool { return now.UnixMilli() < p.PauseUntilMs }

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
	p, now := r.pauseOf(m.Code), r.o.Clock.Wall().UnixMilli()
	if p.PausedAt(r.o.Clock.Wall()) {
		return ReasonEnginePaused
	}
	if j.origin == budget.OriginPerson || m.MinInterval == nil || p.Attempts == 0 {
		return ""
	}
	if iv := m.MinInterval(conf); iv > 0 && now-p.LastAttemptMs < iv.Milliseconds() {
		return ReasonEngineInterval
	}
	return ""
}

// attempt records a start before the engine runs.
func (r *Runner) attempt(code string) {
	r.setPause(code, r.pauseOf(code).Attempt(r.o.Clock.Wall()))
}

// settle records the run's outcome: a refusal starts or doubles the pause, a run that was not
// refused ends the series.
func (r *Runner) settle(code string, res speed.Result, ran bool) {
	p := r.pauseOf(code)
	switch {
	case res.Refused != nil:
		p = p.Refused(r.o.Clock.Wall(), res.Refused.RetryAfter)
		r.logq.add(logLine{level: levelWarn, event: "speed_engine_paused", values: []kv{{"engine", code}}})
	case ran:
		p.Refusals = 0
	default:
		return
	}
	r.setPause(code, p)
}
