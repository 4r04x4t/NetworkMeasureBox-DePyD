package general

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

// fakeEngine records its requests and returns a fixed result.
type fakeEngine struct {
	code string
	res  speed.Result
	err  error
	reqs []speed.Request
}

func (f *fakeEngine) Code() string { return f.code }

func (f *fakeEngine) Run(_ context.Context, req speed.Request) (speed.Result, error) {
	f.reqs = append(f.reqs, req)
	return f.res, f.err
}

func onceWith(t *testing.T, st speedconf.Settings, e *fakeEngine) (int, []Line, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	d := Deps{Clock: clock.New(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), nil), Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no network") },
		Settings: func() speedconf.Settings { return st },
		Engines: func(speedconf.Settings) (map[string]speed.Engine, error) {
			return map[string]speed.Engine{e.code: e}, nil
		}, Out: &out, Stderr: &errOut}
	code := Once(t.Context(), d)
	var lines []Line
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var v Line
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		lines = append(lines, v)
	}
	return code, lines, errOut.String()
}

func readDefaults(t *testing.T) speedconf.Settings {
	t.Helper()
	return speedconf.Read(speedconf.Source{Folder: t.TempDir() + "/none"})
}

// M17-R29 (general build wiring): with the default settings (automated_engine all) a person's
// run of the general build runs LibreSpeed once, decided and without a byte stop, and prints
// its line with the engine's record.
func TestOnceRunsLibreSpeed(t *testing.T) {
	down, up := 93.5e6, 21.25e6
	e := &fakeEngine{code: "librespeed", res: speed.Result{DownBps: &down, UpBps: &up,
		Usage: speed.Usage{BytesDown: 7, BytesUp: 3}, RawJSON: []byte(`{"engine":"librespeed","ping_us":12000}`)}}
	code, lines, errText := onceWith(t, readDefaults(t), e)
	if code != ExitMeasured || len(lines) != 1 || errText != "" {
		t.Fatalf("code %d lines %+v stderr %q", code, lines, errText)
	}
	if l := lines[0]; !wantLine(l, down, up) {
		t.Errorf("line %+v", l)
	}
	r := e.reqs[0]
	if len(e.reqs) != 1 || !personRequest(r) {
		t.Errorf("request %+v", r)
	}
}

func wantLine(l Line, down, up float64) bool {
	return l.Engine == "librespeed" && l.Measured && *l.DownBps == down && *l.UpBps == up && l.BytesDown == 7 &&
		strings.Contains(string(l.Record), `"ping_us":12000`)
}

func personRequest(r speed.Request) bool {
	return r.Trigger == speed.TriggerPerson && r.Budget == (speed.Budget{Decided: true, Unlimited: true}) &&
		r.Plan.Direction == speed.DirectionBoth && r.Dial != nil && r.Clock != nil
}

// The daily data limit is the run's byte stop; a failed run exits 1 with its reason.
func TestOnceBudgetAndFailure(t *testing.T) {
	st := readDefaults(t)
	st.Speedtest.DailyDataLimitMB = 1.5
	e := &fakeEngine{code: "librespeed", res: speed.Result{Reason: speed.ReasonDataBudget}}
	code, lines, _ := onceWith(t, st, e)
	if code != ExitFailed || len(lines) != 1 || lines[0].Measured || lines[0].Reason != string(speed.ReasonDataBudget) {
		t.Fatalf("code %d lines %+v", code, lines)
	}
	if b := e.reqs[0].Budget; b != (speed.Budget{Decided: true, MaxBytes: 1_500_000}) {
		t.Errorf("budget %+v", b)
	}
}

// An automated engine this build lacks runs nothing and says so with a code.
func TestOnceNoEngineChosen(t *testing.T) {
	st := readDefaults(t)
	st.Speedtest.AutomatedEngine = "iperf3"
	e := &fakeEngine{code: "librespeed"}
	code, lines, errText := onceWith(t, st, e)
	if code != ExitFailed || len(lines) != 0 || len(e.reqs) != 0 || errText != "speed test: no_engine_chosen\n" {
		t.Errorf("code %d lines %v reqs %d stderr %q", code, lines, len(e.reqs), errText)
	}
}
