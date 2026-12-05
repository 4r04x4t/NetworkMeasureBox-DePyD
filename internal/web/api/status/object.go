//go:build !router

package status

import (
	"encoding/json"

	"nmb/internal/probe/engine"
	"nmb/internal/report/figures"
	"nmb/internal/report/figures/dec"
)

// The status.get object (F-04e 4.17 with A1; brief 4.1): only the members the general build
// has a source for. The member names are Python's (server.py@ad3758c:3601-3772) for those it
// had.

type object struct {
	SystemInfo      systemInfo        `json:"system_info"`
	IsMeasuring     *bool             `json:"is_measuring"`
	Ping            pingMember        `json:"ping"`
	UptimePct       *dec.Fixed        `json:"uptime_pct"`
	OutagesCount    *int64            `json:"outages_count"`
	TotalOutageSec  *int64            `json:"total_outage_sec"`
	TargetStats     []targetStat      `json:"target_stats"`
	LatestSpeedtest json.RawMessage   `json:"latest_speedtest"`
	SpeedTests      []json.RawMessage `json:"speed_tests"`
	SchedulerStatus scheduler         `json:"scheduler_status"`
	Line            lineMember        `json:"line"`
}

// systemInfo: the version text, the model read once at the start, and the wall time of the
// build (the object is rebuilt at least once a minute). setup is absent until C-11 (R23).
type systemInfo struct {
	FirmwareVersion *string `json:"firmware_version"`
	DeviceModel     *string `json:"device_model"`
	SystemTimeMs    int64   `json:"system_time_ms"`
}

type pingMember struct {
	LossPct  *dec.Fixed `json:"loss_pct"`
	AvgRTTMs *dec.Fixed `json:"avg_rtt_ms"`
	P95RTTMs *dec.Fixed `json:"p95_rtt_ms"`
	JitterMs *dec.Fixed `json:"jitter_ms"`
}

type targetStat struct {
	TargetID int64      `json:"target_id"`
	Addr     string     `json:"addr"`
	Sent     *int64     `json:"sent"`
	Lost     *int64     `json:"lost"`
	LossPct  *dec.Fixed `json:"loss_pct"`
	AvgRTTMs *dec.Fixed `json:"avg_rtt_ms"`
	P95RTTMs *dec.Fixed `json:"p95_rtt_ms"`
}

type scheduler struct {
	Available bool   `json:"available"`
	NextRunTS *int64 `json:"next_run_ts,omitempty"`
}

// figureMembers are the members figures.Compute gives (nil: not known).
type figureMembers struct {
	ping           pingMember
	uptime         *dec.Fixed
	outages, total *int64
	targets        []targetStat // nil: no probe
}

// opt is a figure as a member: null when not known.
func opt(o figures.Opt[dec.Fixed]) *dec.Fixed {
	if !o.OK {
		return nil
	}
	v := o.V
	return &v
}

// figureMembersOf maps the report; with no line ping sent nothing is known (KF-0104: never
// 100 % from nothing), only the targets are listed, their figures null.
func figureMembersOf(rep figures.Report, targets []engine.TargetReading) figureMembers {
	var fm figureMembers
	fm.targets = make([]targetStat, len(targets))
	for i := range targets {
		fm.targets[i] = targetStat{TargetID: int64(i) + 1, Addr: targets[i].Addr.String()}
	}
	for _, ts := range rep.Targets {
		if ts.ID < 1 || ts.ID > int64(len(fm.targets)) || ts.Sent <= 0 {
			continue
		}
		t := &fm.targets[ts.ID-1]
		sent, lost := ts.Sent, ts.Lost
		t.Sent, t.Lost = &sent, &lost
		t.LossPct, t.AvgRTTMs, t.P95RTTMs = opt(ts.LossPct), opt(ts.AvgRTT), opt(ts.P95RTT)
	}
	if rep.Ping.Sent <= 0 {
		return fm
	}
	fm.ping = pingMember{LossPct: opt(rep.Ping.LossPct), AvgRTTMs: opt(rep.Ping.RTT.Mean),
		P95RTTMs: opt(rep.Ping.RTT.P95), JitterMs: opt(rep.Ping.Jitter)}
	fm.uptime = opt(rep.Availability.Pct)
	if fm.uptime != nil {
		n, sec := int64(len(rep.Outages)), (rep.Availability.OutageMs+500)/1000
		fm.outages, fm.total = &n, &sec
	}
	return fm
}

// encode builds the object's bytes (bmu held).
func (v *View) encode(m marks, wall int64) []byte {
	b := &v.b
	o := object{
		SystemInfo:      systemInfo{FirmwareVersion: text(v.d.Version), DeviceModel: text(v.d.Model), SystemTimeMs: wall},
		IsMeasuring:     measuringOf(m),
		Ping:            b.figs.ping,
		UptimePct:       b.figs.uptime,
		OutagesCount:    b.figs.outages,
		TotalOutageSec:  b.figs.total,
		TargetStats:     b.figs.targets,
		LatestSpeedtest: b.speed.latest,
		SpeedTests:      b.speed.tests,
		SchedulerStatus: schedulerOf(m),
		Line:            b.line.member(),
	}
	if o.LatestSpeedtest == nil {
		o.LatestSpeedtest = json.RawMessage("null")
	}
	out, err := json.Marshal(o)
	if err != nil { // cannot happen with these types; an object with nulls is still honest
		return []byte(`{"line":{"state":"unknown","since_ts":null}}`)
	}
	return out
}

// text is a fact read once: "" is not known (null).
func text(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
