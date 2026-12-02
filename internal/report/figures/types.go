// Package figures computes the report's figures from rows the caller read (brief R-01 2, 4.1):
// availability and outages, ping figures, speed figures and status codes, the verdict and the
// setup periods. It is pure: no I/O, no clock, no network, no shared state; the window's end is
// always given by the caller (KF-0253). A value that was not measured is absent (Opt.OK false),
// never 0 or a default (REQ-CL-0126, KF-0033, F-05 P8).
package figures

import (
	"nmb/internal/ownaction/spans"
	"nmb/internal/probe/outage"
	"nmb/internal/report/figures/dec"
	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Opt is an optional value: OK false is "not known", whatever V holds.
type Opt[T any] struct {
	V  T
	OK bool
}

func some[T any](v T) Opt[T] { return Opt[T]{V: v, OK: true} }

// optFixed wraps a computed decimal; a value that could not be computed is absent.
func optFixed(f dec.Fixed, ok bool) Opt[dec.Fixed] { return Opt[dec.Fixed]{V: f, OK: ok} }

// Window is the report's time span [Start, End] in wall-clock Unix milliseconds.
type Window struct{ Start, End int64 }

// Settings are the owner's settings the report uses (config keys isp.*). Speeds are bit/s, 0 is
// "not set".
type Settings struct {
	statuscode.Contract
	ISPName  string // isp.name; "" not set
	LineType string // isp.connection_type; "" not set
}

// Target is one ping target as stored.
type Target struct {
	ID      int64
	Gateway bool // role Local Gateway: in the per-target table, out of the line's figures
	Enabled bool
}

// Minute is one stored ping minute of one target (table ping_minute; times in µs).
type Minute struct {
	Target                 int64
	TS                     int64 // wall ms of the minute's start
	Sent, Lost             int64
	RTTMin, RTTAvg, RTTMax Opt[int64]
	Jitter                 Opt[int64]
}

// PortCheck is one stored port check verdict ("ok", "throttled", "blocked"; anything else is
// not a measured verdict, KF-0467).
type PortCheck struct{ Verdict string }

// SetupCodes are the setup columns of a row (roadmap 4.29); "" is unknown.
type SetupCodes struct{ Mode, Uplink, ISPPath, Source string }

// SetupPeriod is one span of one setup.
type SetupPeriod struct {
	Start, End int64
	SetupCodes
}

// Inputs are the rows of the window, as the caller read them.
type Inputs struct {
	Window
	Settings
	Targets []Target
	Minutes []Minute
	Outages []outage.Row
	// Own are the merged own-action windows from spans.Compute, not clamped to the window.
	Own     spans.Spans
	Speed   []speedstore.Row
	Ports   []PortCheck
	Setup   []SetupPeriod
	IsLocal statuscode.IsLocal // C-05's address rule
}

// Report holds every figure of one window.
type Report struct {
	Window            // as used: a reversed window is empty, a longer one cut to MaxWindowMs
	WindowCut    bool // the window passed in was cut to MaxWindowMs or its ends to TimeBoundMs
	Availability Availability
	Outages      []Outage // counted against the line
	OwnOutages   []Outage // the box's own, not counted
	Ping         PingSummary
	Targets      []TargetStats
	Buckets      []Bucket
	Tests        []Test
	Speed        SpeedSummary
	PortsBad     int64 // throttled or blocked port checks
	Verdict      Verdict
	Reasons      []Reason
	Setup        []SetupPeriod
	SetupChanged bool // more than one setup in the window
	// Invalid counts rows left out because they cannot be true (negative values, lost > sent, an
	// end before the start).
	Invalid int64
}
