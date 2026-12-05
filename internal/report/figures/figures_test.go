package figures

import (
	"slices"
	"strings"
	"testing"

	"nmb/internal/ownaction/spans"
	"nmb/internal/probe/outage"
	"nmb/internal/report/figures/dec"
	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
	"nmb/internal/testbed/reserved"
)

const (
	hourMs = 60 * minuteMs
	t0     = int64(1_800_000_000_000) // a minute boundary, wall ms
	mbit   = 1_000_000
	gwID   = 1
	dnsID  = 2
)

func targets() []Target {
	return []Target{{ID: gwID, Gateway: true, Enabled: true}, {ID: dnsID, Enabled: true}}
}

// minutes gives one answered minute per target for every minute of [from, to).
func minutes(id, from, to int64, lost int64) []Minute {
	var out []Minute
	for ts := from; ts < to; ts += minuteMs {
		out = append(out, Minute{Target: id, TS: ts, Sent: 60, Lost: lost, RTTAvg: some(int64(10_000)),
			RTTMin: some(int64(9_000)), RTTMax: some(int64(12_000)), Jitter: some(int64(500))})
	}
	return out
}

func hourInputs() Inputs {
	return Inputs{Window: Window{Start: t0, End: t0 + hourMs}, Targets: targets(),
		Minutes: minutes(dnsID, t0, t0+hourMs, 0)}
}

func fx(o Opt[dec.Fixed]) string {
	if !o.OK {
		return "unknown"
	}
	return o.V.String()
}

func ip(v int64) *int64   { return &v }
func sp(s string) *string { return &s }

// REQ-CL-0126 / KF-0104: no ping -> availability unknown; with no judged test, verdict unknown.
func TestREQ_CL_0126_NoPingsUnknown(t *testing.T) {
	in := hourInputs()
	in.Minutes = nil
	in.Outages = []outage.Row{{StartTS: t0 + minuteMs, EndTS: t0 + 2*minuteMs}}
	r := Compute(in)
	if r.Availability.Pct.OK || r.Ping.LossPct.OK || r.Verdict != Unknown || r.Ping.RTT.Mean.OK {
		t.Fatalf("got %+v verdict %s", r.Availability, r.Verdict)
	}
}

// KF-0253 / Q1: time without a ping minute is not counted as up.
func TestKF0253_UnmeasuredTimeLeftOut(t *testing.T) {
	in := hourInputs()
	in.Minutes = minutes(dnsID, t0, t0+30*minuteMs, 0) // the box was off for the second half
	in.Outages = []outage.Row{{StartTS: t0 + 10*minuteMs, EndTS: t0 + 13*minuteMs}}
	r := Compute(in)
	a := r.Availability
	if a.CountedMs != 30*minuteMs || a.UnmeasuredMs != 30*minuteMs || a.OutageMs != 3*minuteMs || fx(a.Pct) != "90.00" {
		t.Fatalf("got %+v %s", a, fx(a.Pct))
	}
}

// REQ-CL-0267 / KF-0150: an open outage ends at the next outage or the first answered line minute;
// a gateway answer does not end it; overlaps count once.
func TestREQ_CL_0267_EffectiveEnds(t *testing.T) {
	in := hourInputs()
	in.Minutes = append(minutes(dnsID, t0, t0+hourMs, 0), minutes(gwID, t0, t0+hourMs, 0)...)
	// line minutes lost from :05 to :20 and :40 to :46
	for i := range in.Minutes {
		m := &in.Minutes[i]
		if m.Target == dnsID && ((m.TS >= t0+5*minuteMs && m.TS < t0+20*minuteMs) || (m.TS >= t0+40*minuteMs && m.TS < t0+46*minuteMs)) {
			m.Lost = m.Sent
		}
	}
	in.Outages = []outage.Row{
		{StartTS: t0 + 5*minuteMs},                           // open: ends at :20 (line answer), not :05 (gateway)
		{StartTS: t0 + 10*minuteMs, EndTS: t0 + 12*minuteMs}, // overlaps the first: once
		{StartTS: t0 + 40*minuteMs},                          // open: ended by the next outage
		{StartTS: t0 + 45*minuteMs, EndTS: t0 + 46*minuteMs},
	}
	r := Compute(in)
	if len(r.Outages) != 4 {
		t.Fatalf("outages %+v", r.Outages)
	}
	// sorted by start: :05 open, :10, :40 open, :45
	if e := r.Outages[0].EndTS; !e.OK || e.V != t0+10*minuteMs {
		// the next outage (:10) comes before the first answered line minute (:20)
		t.Fatalf("first end %+v", e)
	}
	if e := r.Outages[2].EndTS; !e.OK || e.V != t0+45*minuteMs {
		t.Fatalf("third end %+v", e)
	}
	if r.Availability.OutageMs != (7+5+1)*minuteMs { // :05-:12, :40-:45, :45-:46
		t.Fatalf("outage ms %d", r.Availability.OutageMs)
	}
	// stored rows not changed
	if in.Outages[0].EndTS != 0 {
		t.Fatal("input changed")
	}
}

func TestREQ_CL_0267_EndedByLineAnswerNotGateway(t *testing.T) {
	in := hourInputs()
	in.Minutes = minutes(gwID, t0, t0+hourMs, 0)
	in.Minutes = append(in.Minutes, minutes(dnsID, t0, t0+20*minuteMs, 0)...)
	in.Minutes = append(in.Minutes, minutes(dnsID, t0+20*minuteMs, t0+30*minuteMs, 60)...)
	in.Minutes = append(in.Minutes, minutes(dnsID, t0+30*minuteMs, t0+hourMs, 0)...)
	in.Outages = []outage.Row{{StartTS: t0 + 20*minuteMs}}
	r := Compute(in)
	if e := r.Outages[0].EndTS; !e.OK || e.V != t0+30*minuteMs || r.Availability.OutageMs != 10*minuteMs {
		t.Fatalf("end %+v, outage %d", e, r.Availability.OutageMs)
	}
}

// KF-0031, REQ-CL-0132, KF-0106: own windows are taken out; an outage that began inside one with
// less than 30 s outside is the box's own; one that began before stays the line's.
func TestREQ_CL_0132_OwnOutages(t *testing.T) {
	in := hourInputs()
	in.Own = spans.Spans{{Start: t0 + 10*minuteMs, End: t0 + 15*minuteMs}}
	in.Outages = []outage.Row{
		{StartTS: t0 + 11*minuteMs, EndTS: t0 + 15*minuteMs + 29_000}, // own: 29 s outside
		{StartTS: t0 + 11*minuteMs, EndTS: t0 + 15*minuteMs + 30_000}, // 30 s outside: the line's
		{StartTS: t0 + 9*minuteMs, EndTS: t0 + 11*minuteMs},           // began before: the line's
	}
	r := Compute(in)
	if len(r.OwnOutages) != 1 || len(r.Outages) != 2 {
		t.Fatalf("own %+v line %+v", r.OwnOutages, r.Outages)
	}
	a := r.Availability
	if a.OwnMs != 5*minuteMs || a.CountedMs != 55*minuteMs {
		t.Fatalf("%+v", a)
	}
	// counted: :09-:10 and :15-:15:30
	if a.OutageMs != minuteMs+30_000 {
		t.Fatalf("outage %d", a.OutageMs)
	}
	// minutes overlapping the own window are out of the ping figures
	if r.Ping.Sent != 55*60 {
		t.Fatalf("sent %d", r.Ping.Sent)
	}
}

// REQ-CL-0132: an outage that began before the window inside an own window that reaches into it.
func TestREQ_CL_0132_RealStartBeforeWindow(t *testing.T) {
	in := hourInputs()
	in.Own = spans.Spans{{Start: t0 - 2*minuteMs, End: t0 + 2*minuteMs}}
	in.Outages = []outage.Row{{StartTS: t0 - minuteMs, EndTS: t0 + 2*minuteMs + 10_000}}
	r := Compute(in)
	if len(r.OwnOutages) != 1 {
		t.Fatalf("%+v", r)
	}
	in.Own = spans.Spans{{Start: t0, End: t0 + 2*minuteMs}} // the real start lies before it
	if r = Compute(in); len(r.Outages) != 1 {
		t.Fatalf("%+v", r)
	}
}

// KF-0105: gateway minutes are out of the line's loss, but in the per-target table.
// F-05 P8: a target with nothing sent has unknown loss.
func TestKF0105_GatewayOutOfLoss(t *testing.T) {
	in := hourInputs()
	in.Minutes = append(in.Minutes, minutes(gwID, t0, t0+hourMs, 60)...)
	in.Targets = append(in.Targets, Target{ID: 3, Enabled: true}, Target{ID: 4, Enabled: false})
	in.Minutes = append(in.Minutes, Minute{Target: 3, TS: t0, Sent: 0}, Minute{Target: 4, TS: t0, Sent: 9, Lost: 9})
	r := Compute(in)
	if fx(r.Ping.LossPct) != "0.00" || r.Ping.Sent != 60*60 {
		t.Fatalf("line %+v", r.Ping)
	}
	ids := []int64{}
	for _, ts := range r.Targets {
		ids = append(ids, ts.ID)
	}
	if !slices.Equal(ids, []int64{1, 2, 3}) || fx(r.Targets[0].LossPct) != "100.00" || r.Targets[2].LossPct.OK {
		t.Fatalf("targets %+v", r.Targets)
	}
}

// KF-0408: min and max latency from the minutes' own min and max (a high max in a low-average
// minute); 15-minute buckets.
func TestKF0408_MinMaxFromMinutes(t *testing.T) {
	in := hourInputs()
	in.Minutes[7].RTTMax = some(int64(250_000))
	in.Minutes[8].RTTMin = some(int64(1_234))
	r := Compute(in)
	if fx(r.Ping.RTT.Max) != "250.00" || fx(r.Ping.RTT.Min) != "1.23" || fx(r.Ping.RTT.Mean) != "10.00" {
		t.Fatalf("%+v", r.Ping.RTT)
	}
	if len(r.Buckets) != 4 || fx(r.Buckets[0].Jitter) != "0.50" || fx(r.Ping.Jitter) != "0.50" {
		t.Fatalf("buckets %+v", r.Buckets)
	}
}

func speedRow(ts int64, status string, down, up *int64) speedstore.Row {
	r := speedstore.Row{TS: ts, Status: status, DownBps: down, UpBps: up, Engine: "ookla"}
	if status != "ok" {
		r.ReasonCode = sp("server_busy")
	}
	return r
}

// REQ-CL-0440 / KF-0407: a skipped row has no values whatever is stored; a completed 0 is a
// measurement.
func TestREQ_CL_0440_SkippedHasNoValues(t *testing.T) {
	in := hourInputs()
	in.OfferedDown = 100 * mbit
	in.Speed = []speedstore.Row{speedRow(t0+1, "skipped_busy", ip(0), ip(0)), speedRow(t0+2, "ok", ip(0), nil)}
	r := Compute(in)
	if r.Tests[0].Down.OK || r.Tests[0].Up.OK || fx(r.Tests[1].Down) != "0.00" || r.Tests[1].Up.OK {
		t.Fatalf("%+v", r.Tests)
	}
	s := r.Speed
	if s.Down.N != 1 || fx(s.Down.Mean) != "0.00" || s.Up.N != 0 || s.Skipped != 1 || s.Total != 2 {
		t.Fatalf("%+v", s)
	}
	if s.Judged != 1 || s.Met != 0 || fx(s.CompliancePct) != "0.0" {
		t.Fatalf("compliance %+v", s)
	}
}

// REQ-CL-0176 / KF-0120 / REQ-CL-0153 / REQ-CL-0127: required speed per measured direction.
func TestREQ_CL_0176_Compliance(t *testing.T) {
	in := hourInputs()
	in.Contract = statuscode.Contract{OfferedDown: 100 * mbit, OfferedUp: 50 * mbit, GuaranteedDown: 90 * mbit}
	in.Speed = []speedstore.Row{
		speedRow(t0+1, "ok", ip(85*mbit), ip(45*mbit)), // down below guaranteed 90 (80 % rule would pass)
		speedRow(t0+2, "ok", ip(95*mbit), ip(40*mbit)), // up exactly 80 % of offered: met
		speedRow(t0+3, "ok", nil, ip(39*mbit)),         // only up judged: not met
		speedRow(t0+4, "ok", nil, nil),                 // nothing measured: not judged
	}
	r := Compute(in)
	s := r.Speed
	if s.Judged != 3 || s.Met != 1 || fx(s.CompliancePct) != "33.3" || s.Successful != 4 {
		t.Fatalf("%+v", s)
	}
	in.Contract = statuscode.Contract{}
	if r = Compute(in); r.Speed.Judged != 0 || r.Speed.CompliancePct.OK {
		t.Fatalf("nothing set: %+v", r.Speed)
	}
}

// REQ-RM-1152 / KF-0033: shares only against a set speed; F-05 P15: shares of the exact mean.
func TestREQ_RM_1152_Shares(t *testing.T) {
	in := hourInputs()
	in.OfferedDown = 300 * mbit
	in.Speed = []speedstore.Row{speedRow(t0+1, "ok", ip(100_004_999), ip(5*mbit)),
		speedRow(t0+2, "ok", ip(100_005_000), nil)}
	r := Compute(in)
	d := r.Speed.Down
	// exact mean 100.0049995 -> 100.00; share of the exact mean 33.33499.. -> 33.3
	if fx(d.Mean) != "100.00" || fx(d.AvgShare.OfOffered) != "33.3" || d.AvgShare.OfGuaranteed.OK {
		t.Fatalf("%+v", d)
	}
	if r.Speed.Up.AvgShare.OfOffered.OK || r.Tests[0].UpShare.OfOffered.OK || fx(r.Tests[0].DownShare.OfOffered) != "33.3" {
		t.Fatalf("up share invented: %+v", r.Tests[0])
	}
}

// REQ-CL-0133, REQ-CL-0158 / KF-0107: LAN tests are listed, without shares, out of the figures.
// Q4: a Wi-Fi test is in the figures but not judged.
func TestREQ_CL_0158_LANAndWiFiOut(t *testing.T) {
	in := hourInputs()
	in.OfferedDown = 100 * mbit
	lanHost := reserved.IPv4(reserved.BlockBoxWAN, 2).String()
	in.IsLocal = func(h string) bool { return h == lanHost }
	lan := speedRow(t0+1, "ok", ip(900*mbit), nil)
	lan.Engine, lan.ServerHost = "iperf3", sp(lanHost+":5201")
	wifi := speedRow(t0+2, "ok", ip(10*mbit), nil)
	wifi.BoundIface = sp("wlan0")
	in.Speed = []speedstore.Row{lan, wifi}
	r := Compute(in)
	if r.Tests[0].Scope != statuscode.ScopeLAN || r.Tests[0].DownShare.OfOffered.OK || fx(r.Tests[0].Down) != "900.00" {
		t.Fatalf("lan %+v", r.Tests[0])
	}
	if r.Speed.Successful != 1 || r.Speed.Down.N != 1 || r.Speed.Judged != 0 || r.Tests[1].Class.Code != statuscode.WiFi {
		t.Fatalf("%+v", r.Speed)
	}
}

// KF-0411, KF-0032: ISP name and line type from the settings or the row, nothing looked up or
// defaulted.
func TestKF0411_NameAndLineType(t *testing.T) {
	in := hourInputs()
	row := speedRow(t0+1, "ok", ip(1), nil)
	row.ISPName, row.ISPNameSource = sp("RowISP"), sp("lookup")
	bare := speedRow(t0+2, "ok", ip(1), nil)
	in.Speed = []speedstore.Row{row, bare}
	r := Compute(in)
	if r.Tests[0].ISPName != "RowISP" || r.Tests[0].ISPNameSource != "lookup" || r.Tests[1].ISPName != "" {
		t.Fatalf("%+v", r.Tests)
	}
	if r.Tests[1].LineType != "" {
		t.Fatalf("line type invented: %q", r.Tests[1].LineType)
	}
	in.ISPName, in.LineType = "Owner ISP", "dsl"
	row.ConnectionType, row.ConnectionTypeSource = sp("fiber"), sp("detected")
	in.Speed = []speedstore.Row{row, bare}
	r = Compute(in)
	if r.Tests[0].ISPName != "Owner ISP" || r.Tests[0].ISPNameSource != SourceSettings ||
		r.Tests[0].LineType != "fiber" || r.Tests[1].LineType != "dsl" || r.Tests[1].LineTypeSource != SourceSettings {
		t.Fatalf("%+v", r.Tests)
	}
	in.ISPName = "Generic ISP"
	if r = Compute(in); r.Tests[1].ISPName != "" {
		t.Fatal("placeholder name shown")
	}
}

// REQ-RM-0207 / KF-0041: setup periods, short gaps and unknowns absorbed, a change flagged.
func TestREQ_RM_0207_SetupPeriods(t *testing.T) {
	a := SetupCodes{Mode: "router", Uplink: "ethernet"}
	b := SetupCodes{Mode: "bridge", Uplink: "ethernet"}
	in := []SetupPeriod{
		{Start: t0 - hourMs, End: t0 + 10*minuteMs, SetupCodes: a},
		{Start: t0 + 10*minuteMs, End: t0 + 11*minuteMs}, // short unknown: absorbed
		{Start: t0 + 11*minuteMs, End: t0 + 20*minuteMs, SetupCodes: a},
		{Start: t0 + 20*minuteMs, End: t0 + 2*hourMs, SetupCodes: b},
	}
	out, changed := setupPeriods(in, Window{Start: t0, End: t0 + hourMs})
	if len(out) != 2 || !changed || out[0].Start != t0 || out[0].End != t0+20*minuteMs || out[1].End != t0+hourMs {
		t.Fatalf("%+v %v", out, changed)
	}
	if _, changed = setupPeriods(in[:3], Window{Start: t0, End: t0 + hourMs}); changed {
		t.Fatal("one setup flagged")
	}
	r := Compute(Inputs{Window: Window{Start: t0, End: t0 + hourMs}, Setup: in})
	if !r.SetupChanged {
		t.Fatal("Compute")
	}
}

// REQ-RE-0151, KF-0389, KF-0054: four neutral verdict codes; anything else is not known.
func TestREQ_RE_0151_VerdictCodes(t *testing.T) {
	for _, v := range Verdicts() {
		if !v.Known() {
			t.Errorf("%s", v)
		}
		for _, word := range []string{"legal", "law", "regulat", "authority", "breach of contract", "violation"} {
			if strings.Contains(string(v), word) {
				t.Errorf("verdict %s carries %q", v, word)
			}
		}
	}
	for _, v := range []Verdict{"", "COMPLIANT", "ok", "failed"} {
		if v.Known() {
			t.Errorf("%q known", v)
		}
	}
}

// REQ-CL-0153: the thresholds at, just below and just above, exact.
func TestREQ_CL_0153_Thresholds(t *testing.T) {
	type tc struct {
		name               string
		counted, out       int64
		sent, lost         int64
		judged, met, ports int64
		want               Verdict
		reasons            []Reason
	}
	cases := []tc{
		{"all good", 1000, 0, 1000, 0, 0, 0, 0, Compliant, nil},
		{"uptime 99.8 at", 1000, 2, 1000, 0, 0, 0, 0, Compliant, nil},
		{"uptime just below 99.8", 10000, 21, 1000, 0, 0, 0, 0, Degraded, []Reason{ReasonUptime}},
		{"uptime 99.0 at", 1000, 10, 1000, 0, 0, 0, 0, Degraded, []Reason{ReasonUptime}},
		{"uptime just below 99.0", 10000, 101, 1000, 0, 0, 0, 0, Breached, []Reason{ReasonUptime}},
		{"loss 0.5 at", 1000, 0, 1000, 5, 0, 0, 0, Compliant, nil},
		{"loss just above 0.5", 1000, 0, 10000, 51, 0, 0, 0, Degraded, []Reason{ReasonLoss}},
		{"loss 2.5 at", 1000, 0, 1000, 25, 0, 0, 0, Degraded, []Reason{ReasonLoss}},
		{"loss just above 2.5", 1000, 0, 10000, 251, 0, 0, 0, Breached, []Reason{ReasonLoss}},
		{"compliance 60 at", 0, 0, 0, 0, 5, 3, 0, Compliant, nil},
		{"compliance just below 60", 0, 0, 0, 0, 1000, 599, 0, Breached, []Reason{ReasonSpeed}},
		{"ports", 1000, 0, 1000, 0, 0, 0, 1, Degraded, []Reason{ReasonPorts}},
		{"Q5 ports, nothing known", 0, 0, 0, 0, 0, 0, 1, Unknown, []Reason{ReasonPorts}},
	}
	for _, c := range cases {
		rep := Report{}
		rep.Availability.CountedMs, rep.Availability.OutageMs = c.counted, c.out
		rep.Availability.Pct.OK = c.counted > 0
		rep.Ping.Sent, rep.Ping.Lost = c.sent, c.lost
		rep.Speed.Judged, rep.Speed.Met = c.judged, c.met
		var ports []PortCheck
		for range c.ports {
			ports = append(ports, PortCheck{Verdict: "throttled"})
		}
		ports = append(ports, PortCheck{Verdict: "unknown"}, PortCheck{Verdict: "ok"}) // not measured bad
		judgeVerdict(&rep, ports)
		if rep.Verdict != c.want || !slices.Equal(rep.Reasons, c.reasons) {
			t.Errorf("%s: %s %v", c.name, rep.Verdict, rep.Reasons)
		}
	}
}

// Invalid rows are left out and counted, never panic.
func TestInvalidRowsCounted(t *testing.T) {
	in := hourInputs()
	in.Minutes = append(in.Minutes, Minute{Target: dnsID, TS: t0, Sent: 1, Lost: 2})
	in.Outages = []outage.Row{{StartTS: t0 + 10, EndTS: t0}}
	in.Speed = []speedstore.Row{speedRow(t0, "ok", ip(-1), nil)}
	r := Compute(in)
	if r.Invalid != 3 || len(r.Tests) != 0 || len(r.Outages) != 0 {
		t.Fatalf("invalid %d", r.Invalid)
	}
	if r = Compute(Inputs{Window: Window{Start: 5, End: 1}}); r.Availability.Pct.OK {
		t.Fatal("reversed window")
	}
}
