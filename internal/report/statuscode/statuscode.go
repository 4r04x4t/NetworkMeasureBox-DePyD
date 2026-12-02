// Package statuscode gives one status code to a speed test row, the same in every report and
// CSV (brief R-01 2.5, 4.3; REQ-CL-0111, REQ-CL-0163, KF-0116, KF-0098, KF-0410). The code is
// taken from the row's status and reason_code, never from words in the error text; the Python
// text rule is kept only for old rows without a reason_code (owner question Q2, default), and
// such a result is marked Legacy.
package statuscode

import (
	"strings"

	"nmb/internal/speedstore"
)

// Code is a status code of the one neutral list (spec/codes/status.json, proposed: B3).
type Code uint8

// The codes R-01 produces (status_codes.py@ad3758c:1-15).
const (
	Valid        Code = 1  // valid measurement
	BelowSpeed   Code = 6  // below the guaranteed speed, or below 40 % of the offered speed
	Timeout      Code = 7  // invalid: timeout
	SkippedOther Code = 9  // skipped: other traffic seen on the line
	SkippedNone  Code = 10 // skipped: no test could run
	Error        Code = 12 // error or unknown status
	WiFi         Code = 14 // Wi-Fi measurement
)

// Known reports whether c is one of the codes of the list; an unknown stored code shows as
// unknown, never as a near one (KF-0389, KF-0054).
func (c Code) Known() bool {
	switch c {
	case Valid, BelowSpeed, Timeout, SkippedOther, SkippedNone, Error, WiFi:
		return true
	}
	return false
}

// Codes lists every code, for the code list check.
func Codes() []Code {
	return []Code{Valid, BelowSpeed, Timeout, SkippedOther, SkippedNone, Error, WiFi}
}

// Direction is a measured direction a code 6 names.
type Direction string

// The directions.
const (
	Down Direction = "download"
	Up   Direction = "upload"
)

// Basis says which required speed a code 6 is about.
type Basis string

// The bases.
const (
	BasisNone       Basis = ""
	BasisGuaranteed Basis = "guaranteed"
	BasisOffered    Basis = "offered_40"
)

// FarBelowOfferedPct is the share of the offered speed below which a test is code 6 when no
// guaranteed speed decides (status_codes.py@ad3758c:19, NMB's own rule; owner question Q6).
const FarBelowOfferedPct = 40

// Contract holds the speeds the owner set, in bit/s; 0 is "not set" (C-01 validates the
// values: non-negative and finite).
type Contract struct {
	OfferedDown, OfferedUp       int64
	GuaranteedDown, GuaranteedUp int64
}

// Result is the classification of one row.
type Result struct {
	Code       Code
	Basis      Basis
	Directions []Direction
	// Legacy: decided by Python's error-text rule (a row without reason_code).
	Legacy bool
	// NotJudged: a completed test that measured no ISP line (scope lan): code 1 without any
	// judgement against the offered or guaranteed speed (REQ-CL-0133, REQ-CL-0158, KF-0107).
	NotJudged bool
}

// Row statuses (speedstore check.go).
const (
	statusOK      = "ok"
	statusSkipped = "skipped_busy"
	statusError   = "error"
)

// Classify gives the row's status code (status_codes.py@ad3758c:46-75, corrected: Wi-Fi from the
// interface only, the reason from reason_code, the contract only for a test of the line). sc is
// the row's scope (ScopeOf).
func Classify(r speedstore.Row, c Contract, sc Scope) Result {
	switch r.Status {
	case statusOK:
		if sc != ScopeInternet {
			return Result{Code: Valid, NotJudged: true}
		}
		return classifyOK(r, c)
	case statusSkipped:
		return classifySkipped(r)
	case statusError:
		return classifyError(r)
	}
	return Result{Code: Error}
}

func classifyOK(r speedstore.Row, c Contract) Result {
	if r.BoundIface != nil && IsWiFiIface(*r.BoundIface) {
		return Result{Code: WiFi}
	}
	down, up := measured(r.DownBps), measured(r.UpBps)
	if dirs := below(down, up, c.GuaranteedDown, c.GuaranteedUp, 100); len(dirs) > 0 {
		return Result{Code: BelowSpeed, Basis: BasisGuaranteed, Directions: dirs}
	}
	if dirs := below(down, up, c.OfferedDown, c.OfferedUp, FarBelowOfferedPct); len(dirs) > 0 {
		return Result{Code: BelowSpeed, Basis: BasisOffered, Directions: dirs}
	}
	return Result{Code: Valid}
}

// measured returns a stored speed; a negative value is no measurement.
func measured(v *int64) *int64 {
	if v == nil || *v < 0 {
		return nil
	}
	return v
}

// below lists the measured directions under pct % of a set speed (exact: got*100 < need*pct).
func below(down, up *int64, needDown, needUp int64, pct int64) []Direction {
	var dirs []Direction
	for _, d := range []struct {
		got  *int64
		need int64
		dir  Direction
	}{{down, needDown, Down}, {up, needUp, Up}} {
		if d.got != nil && d.need > 0 && lessShare(*d.got, d.need, pct) {
			dirs = append(dirs, d.dir)
		}
	}
	return dirs
}

// lessShare reports got*100 < need*pct without overflow (all values non-negative).
func lessShare(got, need, pct int64) bool {
	return mulLess(u64(got), 100, u64(need), u64(pct))
}

// Reasons that decide a code (brief 4.3). Code 9 needs a reason that means other traffic seen
// on the line; none exists yet (B2, M-03). "busy" is written when the box's own measuring lock
// was not free in time (runner.go, schedule.go): an own reason, so 10 like every other skip.
const (
	reasonTimeout       = "timeout"
	reasonCycleDeadline = "cycle_deadline"
)

func classifySkipped(r speedstore.Row) Result {
	if r.ReasonCode == nil {
		return legacySkipped(r.Error)
	}
	return Result{Code: SkippedNone}
}

func classifyError(r speedstore.Row) Result {
	if r.ReasonCode == nil {
		return legacyError(r.Error)
	}
	switch *r.ReasonCode {
	case reasonTimeout, reasonCycleDeadline:
		return Result{Code: Timeout}
	}
	return Result{Code: Error}
}

// legacySkipped is Python's text rule for an old row (status_codes.py@ad3758c:67-70).
func legacySkipped(e *string) Result {
	t := lowerText(e)
	if (strings.Contains(t, "traffic") && !strings.Contains(t, "not visible")) ||
		strings.Contains(t, "busy") || strings.Contains(t, "in use") {
		return Result{Code: SkippedOther, Legacy: true}
	}
	return Result{Code: SkippedNone, Legacy: true}
}

// legacyError is Python's text rule for an old row (status_codes.py@ad3758c:71-74).
func legacyError(e *string) Result {
	t := lowerText(e)
	if strings.Contains(t, "timeout") || strings.Contains(t, "timed out") {
		return Result{Code: Timeout, Legacy: true}
	}
	return Result{Code: Error, Legacy: true}
}

// maxErrorText caps how much of a stored error text is looked at.
const maxErrorText = 4096

func lowerText(e *string) string {
	if e == nil {
		return ""
	}
	s := *e
	if len(s) > maxErrorText {
		s = s[:maxErrorText]
	}
	return strings.ToLower(s)
}
