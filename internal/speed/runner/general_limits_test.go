//go:build !router

package runner

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// The general build's multi-engine runner, part 2: rows, limits, metering and engine errors
// (helpers in general_test.go).

// R7: each row's engine column and summary are the engine that ran.
func TestRowEngineColumn(t *testing.T) {
	m := newMulti(t, nil, nil)
	v := m.personEngine("all")
	if len(v.Rows) != 2 || v.Rows[0].Engine != "librespeed" || v.Rows[1].Engine != "iperf3" {
		t.Fatalf("summaries %+v", v.Rows)
	}
	if got := engines(m.rows()); got != "librespeed:ok,iperf3:ok" {
		t.Fatalf("rows %s", got)
	}
}

// R7, P3: a job-wide skip row (cancelled before its first engine) carries the job's first
// planned engine (F-04b has no "all").
func TestSkipRowEngineAll(t *testing.T) {
	m := newMulti(t, nil, nil)
	release := make(chan struct{})
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		<-release
		return okResult(), nil
	})
	first, _, _ := m.r.SubmitEngine(budget.OriginPerson, "librespeed")
	second, _, err := m.r.SubmitEngine(budget.OriginPerson, "all")
	if err != nil {
		t.Fatal(err)
	}
	m.r.Stop(second)
	close(release)
	m.waitJob(first)
	m.waitJob(second)
	rows := m.rows()
	if got := engines(rows); got != "librespeed:skipped_busy,librespeed:ok" && got != "librespeed:ok,librespeed:skipped_busy" {
		t.Fatalf("rows %s", got)
	}
}

// R7, REQ-CL-0013: engine_version, duration and trigger per row.
func TestEngineVersionPerEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.personEngine("all")
	rows := m.rows()
	if str(rows[0].EngineVersion) != "m17.1" || str(rows[1].EngineVersion) != "m09a.1" {
		t.Fatalf("versions %s %s", str(rows[0].EngineVersion), str(rows[1].EngineVersion))
	}
}

func TestRowDurationVersionMode(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		m.clk.Advance(3 * time.Second)
		return okResult(), nil
	})
	m.personEngine("librespeed")
	row := m.rows()[0]
	if row.DurationMs == nil || *row.DurationMs < 3000 || row.Trigger != "manual" || str(row.EngineVersion) != "m17.1" {
		t.Fatalf("row %+v", row)
	}
}

// R8: the daily limit is shared: the first engine uses the day, the second is skipped.
func TestDailyLimitSharedAcrossEngines(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Speedtest.DailyDataLimitMB = 2 })
	m.links.step = 1_500_000
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	rows := m.rows()
	if len(rows) != 2 || rows[0].Status != "ok" || rows[1].Engine != "iperf3" || str(rows[1].ReasonCode) != "daily_limit_reached" {
		t.Fatalf("rows %s %s", engines(rows), str(rows[len(rows)-1].ReasonCode))
	}
}

// R8: each engine's bytes are counted before the next engine is admitted.
func TestBytesCountedBeforeNextEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	var seen []int64
	m.eng.set(func(context.Context, speed.Request) speed.Result {
		u, _ := m.store.Store.UsageView()
		seen = append(seen, u.DayBytes)
		return okResult()
	})
	m.personEngine("all")
	if adds := m.store.adds(); len(adds) != 2 || len(seen) != 1 || seen[0] < adds[0] || adds[0] <= 0 {
		t.Fatalf("adds %v, day bytes seen by iperf3 %v", adds, seen)
	}
}

// R8: a metered link needs a decision for every engine run: a scheduled run is refused for
// each engine; the cap row is throttled per link, reason and class as today (one row an hour).
func TestMeteredDecisionPerEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.links.metered = true
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if len(m.ls.calls()) != 0 || len(m.eng.calls()) != 0 {
		t.Fatalf("ran on a metered link: %d %d", len(m.ls.calls()), len(m.eng.calls()))
	}
	rows := m.rows()
	if len(rows) != 1 || rows[0].Engine != "librespeed" || str(rows[0].ReasonCode) != "metered_undecided" {
		t.Fatalf("rows %s", engines(rows))
	}
}

// R14: an engine whose settings refuse it writes one engine_config row; the job goes on.
func TestEngineConfigRefusedRowAndGoOn(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.makeErr.Store(true)
	m.personEngine("all")
	rows := m.rows()
	if got := engines(rows); got != "librespeed:skipped_busy,iperf3:ok" || str(rows[0].ReasonCode) != "engine_config" {
		t.Fatalf("rows %s", got)
	}
}

// Section 11 minor: the engine_config row at most once per engine and class an hour.
func TestEngineConfigRowThrottled(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.makeErr.Store(true)
	m.personEngine("librespeed")
	m.personEngine("librespeed")
	if n := len(m.rows()); n != 1 {
		t.Fatalf("%d rows", n)
	}
	m.clk.Advance(time.Hour)
	m.personEngine("librespeed")
	if n := len(m.rows()); n != 2 {
		t.Fatalf("%d rows after an hour", n)
	}
}

// B2: an HTTP engine's scheduled unreachable server is stored as a failed row.
func TestScheduledHTTPUnreachableStoredFailed(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.edit(func(c *speedconf.Settings) { c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineLibrespeed })
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		return speed.Result{Reason: speed.ReasonServerUnreachable}, nil
	})
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	rows := m.rows()
	if len(rows) != 1 || rows[0].Status != "error" || str(rows[0].ReasonCode) != "server_unreachable" {
		t.Fatalf("rows %s", engines(rows))
	}
}

// B2, REQ-CL-0084: iPerf3's unreachable server in a scheduled mixed run writes no row.
func TestIperf3UnreachableInMixedNoRow(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.eng.set(func(context.Context, speed.Request) speed.Result {
		return speed.Result{Reason: speed.ReasonServerUnreachable}
	})
	m.r.Start()
	m.pass(2*time.Minute, time.Minute)
	if got := engines(m.rows()); got != "librespeed:ok" {
		t.Fatalf("rows %s", got)
	}
}

// S1: every connection of an HTTP engine uses the admitted link's family; the other family is
// refused and marked link_mismatch.
func TestHTTPDialBoundToAdmittedFamily(t *testing.T) {
	m := newMulti(t, nil, nil)
	var nets []string
	m.r.o.Dial = func(_ context.Context, network, addr string) (net.Conn, error) {
		nets = append(nets, network+" "+addr)
		return nil, errors.New("no")
	}
	m.ls.set(func(ctx context.Context, req speed.Request) (speed.Result, error) {
		_, e4 := req.Dial(ctx, "tcp", "192.0.2.20:443")
		_, e6 := req.Dial(ctx, "tcp", "[2001:db8::20]:443")
		_, _ = req.Dial(ctx, "tcp", "speed.example:443")
		if e4 == nil || e6 == nil || !errors.Is(e6, errLinkMismatch) {
			t.Errorf("dials: %v %v", e4, e6)
		}
		return speed.Result{Reason: speed.ReasonServerUnreachable}, nil
	})
	m.personEngine("librespeed")
	if len(nets) != 2 || nets[0] != "tcp4 192.0.2.20:443" || nets[1] != "tcp4 192.0.2.30:443" || m.lookups[0] != "ip4 speed.example" {
		t.Fatalf("dials %v", nets)
	}
	if raw := str(m.rows()[0].RawJSON); !strings.Contains(raw, `"link_mismatch":true`) {
		t.Fatalf("raw %s", raw)
	}
}

// S2: an engine error stores its row and the job goes on.
func TestEngineErrorJobContinues(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) { panic("engine") })
	m.personEngine("all")
	rows := m.rows()
	if got := engines(rows); got != "librespeed:error,iperf3:ok" || str(rows[0].ReasonCode) != "engine_error" {
		t.Fatalf("rows %s", got)
	}
}

// S2: an engine whose deadline would pass the job's bound is skipped (cycle_time, no row) and
// the next engine is still tried.
func TestCycleTimeSkipsOnlyThatEngine(t *testing.T) {
	m := newMulti(t, nil, nil)
	mk := m.maker()
	mk.Bounds = func(speedconf.Settings) (time.Duration, uint64) { return cycleBound + time.Second, 1 }
	m.r.o.Engines = []EngineMaker{mk}
	v := m.personEngine("all")
	if got := engines(m.rows()); got != "iperf3:ok" || v.Rows[0].ReasonCode != "cycle_time" {
		t.Fatalf("rows %s, %+v", got, v.Rows)
	}
}

// REQ-RM-1156, REQ-CL-0012, REQ-CL-0166: each row its own ts, the job's cycle_ts shared.
func TestMixedRowsOwnTSSharedCycleTS(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		m.clk.Advance(20 * time.Second)
		return okResult(), nil
	})
	m.personEngine("all")
	rows := m.rows()
	if len(rows) != 2 || rows[0].TS == rows[1].TS || *rows[0].CycleTS != *rows[1].CycleTS || *rows[0].CycleTS != rows[0].TS {
		t.Fatalf("ts %d %d cycle %d %d", rows[0].TS, rows[1].TS, *rows[0].CycleTS, *rows[1].CycleTS)
	}
}

// REQ-RM-1162, REQ-RM-1164: the run's facts are taken per engine row (link, class at its start).
func TestSetupPerEngineRow(t *testing.T) {
	m := newMulti(t, nil, nil)
	m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
		m.links.mu.Lock()
		m.links.class = "wifi"
		m.links.mu.Unlock()
		return okResult(), nil
	})
	m.personEngine("all")
	rows := m.rows()
	if !strings.Contains(str(rows[0].RawJSON), `"link_class":"wired"`) || !strings.Contains(str(rows[1].RawJSON), `"link_class":"wifi"`) {
		t.Fatalf("raw %s | %s", str(rows[0].RawJSON), str(rows[1].RawJSON))
	}
}

// REQ-CL-0175, REQ-CL-0199: LibreSpeed's client address only when public; ping and jitter kept.
func TestLibreSpeedClientIPPublicOnly(t *testing.T) {
	for ip, want := range map[string]string{"203.0.113.7": "", "8.8.8.8": "8.8.8.8", "10.0.0.2": "<nil>",
		"100.64.1.1": "<nil>", "169.254.1.1": "<nil>", "2001:4860::8888": "v6"} {
		m := newMulti(t, nil, nil)
		m.ls.set(func(context.Context, speed.Request) (speed.Result, error) {
			r := okResult()
			r.RawJSON = []byte(`{"ping_us":12000,"jitter_us":900,"client_ip":"` + ip + `"}`)
			return r, nil
		})
		m.personEngine("librespeed")
		row := m.rows()[0]
		got := str(row.ClientIP)
		if row.ClientIPv6 != nil {
			got = "v6"
		}
		if want == "" {
			want = ip
		}
		if got != want || row.PingUs == nil || *row.PingUs != 12000 || (got != "<nil>") != (row.ClientIPSource != nil) {
			t.Errorf("%s: %s, ping %v, source %v", ip, got, row.PingUs, row.ClientIPSource)
		}
	}
}
