// Package budget is M-05a-min of package M-04a (brief M-04a R9-R11, D6-D10; M-05 3.2-3.4 in their
// smallest form): the admission of one speed test run against the [data_cap] caps and the box's
// daily limit, with the byte budget the engine gets, and the amount a run is counted with. It is
// pure: the settings, the usage counters and the link's class come in, a verdict goes out. It
// opens no file and keeps no state; the refusal pause, the Ookla hour, the USB daily limit and
// declared line types are not here (M-05).
package budget

import (
	"math"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speedstore"
)

// Class is the kind of link a run uses (M-05 3.1.2, spec/codes/data_cap_link.json).
type Class string

// The classes.
const (
	ClassWired Class = "wired"
	ClassWifi  Class = "wifi"
	ClassUSB   Class = "usb"
	ClassLAG   Class = "lag"
)

// Origin says who started the run: a scheduled (automatic) run is admitted against every cap, a
// person's only against the metered-link decision (M-05 CR-1).
type Origin int

// The origins.
const (
	OriginScheduled Origin = iota
	OriginPerson
)

// The verdict's reasons (M-04 3.6.4 codes; data_count_failed is M-05 3.4.2's).
const (
	ReasonMeteredUndecided speed.Reason = "metered_undecided"
	ReasonCountFailed      speed.Reason = "data_count_failed"
	ReasonCapReached       speed.Reason = "cap_reached"
	ReasonDailyLimit       speed.Reason = "daily_limit_reached"
)

// Decisions of [data_cap] decision_<link> (F-04a 3.5.23).
const (
	decisionNone      = ""
	decisionCap       = "cap"
	decisionUnlimited = "unlimited"
)

// bytesPerMB: a cap's MB are 10^6 bytes, as Python counts them (M-05 3.2.3).
const bytesPerMB = 1_000_000

// usbLineType is the connection type of a USB link (M-05 3.1.3): mobile, whatever the home line is.
const usbLineType = "fwa"

// Input is what one admission looks at.
type Input struct {
	Origin   Origin
	Link     string // the interface the run uses
	Class    Class
	Settings speedconf.Settings
	// Usage is the store's counters in the windows of now; UsageOK false: they cannot be trusted
	// (the stick's file refused, or a clock that counts into no window).
	Usage   speedstore.Usage
	UsageOK bool
	// Overshoot is what the engine may move past its MaxBytes (socket buffers in flight).
	Overshoot uint64
}

// Verdict is the admission: Reason "" admits with Budget, any other reason refuses the run.
type Verdict struct {
	Reason speed.Reason
	Budget speed.Budget
	// Remaining is the smallest amount left under the caps that apply (bytes); valid when Capped.
	Remaining uint64
	Capped    bool
}

// unlimited is the budget of a run no cap governs.
func unlimited() speed.Budget { return speed.Budget{Decided: true, Unlimited: true} }

// Admit decides one run (M-05 3.4.2 in the order of its table, the checks this package has).
func Admit(in Input) Verdict {
	lc := linkCap(in.Settings.DataCap, in.Class)
	if lc.undecided {
		return Verdict{Reason: ReasonMeteredUndecided}
	}
	if in.Origin == OriginPerson {
		return Verdict{Budget: unlimited()}
	}
	limits := capsOf(in, lc)
	if len(limits) == 0 {
		return Verdict{Budget: unlimited()}
	}
	if !in.UsageOK {
		return Verdict{Reason: ReasonCountFailed}
	}
	remaining := uint64(math.MaxUint64)
	for _, l := range limits {
		if l.used >= l.limit {
			return Verdict{Reason: l.reason}
		}
		remaining = min(remaining, uint64(l.limit-l.used)) // #nosec G115 -- limit > used >= 0
	}
	v := Verdict{Remaining: remaining, Capped: true}
	if remaining <= in.Overshoot {
		v.Reason = speed.ReasonDataBudget
		return v
	}
	v.Budget = speed.Budget{Decided: true, MaxBytes: remaining - in.Overshoot}
	return v
}

// limit is one cap that governs a scheduled run: its amount and what is used of it, in bytes.
type limit struct {
	limit, used int64
	reason      speed.Reason
}

// capsOf lists the caps of a scheduled run: the link's period cap, the type cap of a USB link
// whose decision is cap, and the box's daily limit (M-05 3.3.2, 3.3.3, 3.4.4).
func capsOf(in Input, lc linkLimit) []limit {
	var out []limit
	used := linkPeriodBytes(in.Usage, in.Link)
	if lc.capMB > 0 {
		out = append(out, limit{limit: mbBytes(lc.capMB), used: used, reason: ReasonCapReached})
	}
	if in.Class == ClassUSB && in.Settings.DataCap.DecisionUSB == decisionCap {
		if t := in.Settings.DataCap.ByType[usbLineType]; t > 0 {
			// The type counter is the link's here: a USB link is the only one of type fwa (D7).
			out = append(out, limit{limit: mbBytes(t), used: used, reason: ReasonCapReached})
		}
	}
	if d := in.Settings.Speedtest.DailyDataLimitMB; d > 0 {
		out = append(out, limit{limit: int64(math.Ceil(d * bytesPerMB)), used: in.Usage.DayBytes, reason: ReasonDailyLimit})
	}
	return out
}

func mbBytes(mb int64) int64 {
	if mb > math.MaxInt64/bytesPerMB {
		return math.MaxInt64
	}
	return mb * bytesPerMB
}

// linkPeriodBytes is what the period counted on link (0 when it has no row: nothing counted).
func linkPeriodBytes(u speedstore.Usage, link string) int64 {
	for _, l := range u.Links {
		if l.Link == link {
			return l.PeriodBytes
		}
	}
	return 0
}

// linkLimit is the effective cap of a link (M-05 3.3.2): a number of MB (0: none), or undecided.
type linkLimit struct {
	capMB     int64
	undecided bool
}

// Metered says whether a link of class c is metered (M-05 3.3.1; D7: only a USB link here, no line
// type is declared and no Android hint is read).
func Metered(c Class) bool { return c == ClassUSB }

// linkCap is the table of M-05 3.3.2.
func linkCap(dc speedconf.DataCap, c Class) linkLimit {
	decision, number := decisionOf(dc, c)
	metered := Metered(c)
	switch decision {
	case decisionCap:
		if number.Set {
			return linkLimit{capMB: number.Value}
		}
		return linkLimit{undecided: metered}
	case decisionUnlimited:
		return linkLimit{}
	default:
		return linkLimit{undecided: metered}
	}
}
