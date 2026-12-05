//go:build !router

package auto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/runner"
)

func TestHostPortOK(t *testing.T) {
	for s, want := range map[string]bool{"192.0.2.1:5201": true, "[2001:db8::1]:5202": true, "iperf.example.net:5201": true,
		"192.0.2.1": false, "192.0.2.1:0": false, "192.0.2.1:65536": false, "a b:1": false, "x;y:1": false, "h:01": false,
		"[fe80::1%eth0]:1": false, ":5201": false, "host:5201\n": false} {
		if got := hostPortOK(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func FuzzHostPortOK(f *testing.F) {
	f.Add("192.0.2.1:5201")
	f.Add("[::1]:1")
	f.Fuzz(func(t *testing.T, s string) {
		if hostPortOK(s) && (strings.ContainsAny(s, " \n\r\t;/\\\"'") || len(s) > maxServer+2) {
			t.Fatalf("took %q", s)
		}
	})
}

func conf() speedconf.Settings {
	var c speedconf.Settings
	c.Speedtest.ScheduleMode = schema.SpeedtestScheduleModeScheduled
	c.Speedtest.AutomatedEngine = schema.SpeedtestAutomatedEngineAll
	c.Speedtest.MixedEngines = []string{"ookla", "iperf3"}
	c.Iperf.TargetHost, c.Iperf.TargetPort = "192.0.2.10", 5201
	c.Iperf.ExtraServers = []string{"192.0.2.11:5201", "192.0.2.10:5201"}
	return c
}

// The view: the cron, the next run, Ookla's warning from the cron's shortest gap, the gate's
// threshold and newest sample (a rate not read is null, never 0), the servers without repeats.
func TestView(t *testing.T) {
	wall := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	auto := runner.Auto{Cron: "*/15 * * * *", Gate: runner.Gate{Mode: runner.GatePercent, Percent: 2, Kbps: 500, ContractDownMbps: 100}}
	st := runner.Status{NextRunTS: wall.Add(15 * time.Minute).UnixMilli(), IntervalS: 3600}
	st.Sched.State = "waiting"
	st.Gate = runner.GateStatus{Known: true, TS: wall.UnixMilli(), Unreadable: true}
	v := viewOf(conf(), auto, st, wall)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"kind":"cron"`, `"cron":"*/15 * * * *"`, `"gap_min":15`, `"warn":true`, `"effective_kbps":2000`,
		`"basis":"contract"`, `"rate_kbps":null`, `"iperf3_servers":["192.0.2.10:5201","192.0.2.11:5201"]`, `"safe_min":60`} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s in %s", want, s)
		}
	}
	auto.Cron = ""
	if v = viewOf(conf(), auto, st, wall); v.Ookla.Warn || v.Schedule.Kind != "interval" || *v.Ookla.GapMin != 60 {
		t.Fatalf("intervals: %+v", v)
	}
}

func TestNewNeedsParts(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("made without parts")
	}
}

// LOGFIX 6: the gate's live state, its last skip and the link it sampled.
func TestGateStateView(t *testing.T) {
	g := runner.Gate{Mode: runner.GateFixed, Kbps: 500}
	if v := gateOf(runner.Gate{}, runner.GateStatus{}); v.State != "off" || v.LastSkipTS != nil {
		t.Fatalf("off %+v", v)
	}
	if v := gateOf(g, runner.GateStatus{}); v.State != runner.GateStateUnknown {
		t.Fatalf("no sample %+v", v)
	}
	w := gateOf(g, runner.GateStatus{Known: true, State: runner.GateStateWaiting, ThresholdKbps: 500, LastGatedTS: 7})
	if w.State != runner.GateStateWaiting || w.Last != nil || w.LastSkipTS == nil || *w.LastSkipTS != 7 || w.EffectiveKbps != 500 {
		t.Fatalf("waiting %+v", w)
	}
	b := gateOf(g, runner.GateStatus{Known: true, State: runner.GateStateBusy, Gated: true, RateKbps: 900, Link: "eth0"})
	if b.State != runner.GateStateBusy || b.Last == nil || *b.Last.RateKbps != 900 || b.Last.Link != "eth0" {
		t.Fatalf("busy %+v", b)
	}
}
