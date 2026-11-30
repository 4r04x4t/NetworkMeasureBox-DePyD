package general

import (
	"context"
	"encoding/json"
	"io"
	"math"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
)

// Exit codes of Once.
const (
	ExitMeasured = 0 // every planned engine measured
	ExitFailed   = 1 // an engine failed, or none of this build's engines is chosen
)

// bytesPerMB is the unit of daily_data_limit_mb (M-05 3.4.4, internal/speed/budget).
const bytesPerMB = 1_000_000

// Deps are the outside parts of one foreground run.
type Deps struct {
	Clock    clock.Clock
	Dial     speed.DialFunc
	Settings func() speedconf.Settings
	// Engines makes this build's engines from a read of the settings, by code.
	Engines func(speedconf.Settings) (map[string]speed.Engine, error)
	Out     io.Writer // one JSON line per engine run
	Stderr  io.Writer
}

// Line is the JSON line of one engine run on Out.
type Line struct {
	Engine    string          `json:"engine"`
	Measured  bool            `json:"measured"`
	Reason    string          `json:"reason,omitempty"`
	DownBps   *float64        `json:"down_bps"`
	UpBps     *float64        `json:"up_bps"`
	BytesDown uint64          `json:"bytes_down"`
	BytesUp   uint64          `json:"bytes_up"`
	Record    json.RawMessage `json:"record,omitempty"`
}

// Once runs the run a person asks for (trigger manual): the engines Plan gives for the
// automated engine, one after the other, each with the daily data limit as its byte stop.
func Once(ctx context.Context, d Deps) int {
	st := d.Settings()
	engines, err := d.Engines(st)
	if err != nil {
		return fail(d.Stderr, "engine_config")
	}
	plan := Plan(st.Speedtest, speed.TriggerPerson, "", codes(engines), nil, 0)
	if len(plan) == 0 {
		return fail(d.Stderr, "no_engine_chosen")
	}
	code := ExitMeasured
	for _, c := range plan {
		if !runOne(ctx, d, engines[c], st) {
			code = ExitFailed
		}
	}
	return code
}

func runOne(ctx context.Context, d Deps, e speed.Engine, st speedconf.Settings) bool {
	req := speed.Request{Dial: d.Dial, Clock: d.Clock, Budget: budgetOf(st), Trigger: speed.TriggerPerson,
		Plan: speed.Plan{Direction: speed.DirectionBoth}}
	res, err := e.Run(ctx, req)
	if err != nil {
		res = speed.Result{Reason: speed.Reason("engine_error")}
	}
	l := Line{Engine: e.Code(), Measured: res.Reason == "", Reason: string(res.Reason), DownBps: res.DownBps,
		UpBps: res.UpBps, BytesDown: res.Usage.BytesDown, BytesUp: res.Usage.BytesUp}
	if json.Valid(res.RawJSON) {
		l.Record = res.RawJSON
	}
	b, _ := json.Marshal(l) // #nosec G117 -- plain fields only; Marshal cannot fail here
	_, _ = d.Out.Write(append(b, '\n'))
	return l.Measured
}

// budgetOf: a person's run is decided; daily_data_limit_mb, when set, is its byte stop.
func budgetOf(st speedconf.Settings) speed.Budget {
	mb := st.Speedtest.DailyDataLimitMB
	if mb <= 0 {
		return speed.Budget{Decided: true, Unlimited: true}
	}
	return speed.Budget{Decided: true, MaxBytes: uint64(math.Ceil(mb * bytesPerMB))}
}

func codes(m map[string]speed.Engine) []string {
	out := make([]string, 0, len(m))
	for c := range m {
		out = append(out, c)
	}
	return out
}

// fail writes the code of a run that could not start (a code only, never a value).
func fail(w io.Writer, code string) int {
	_, _ = io.WriteString(w, "speed test: "+code+"\n")
	return ExitFailed
}
