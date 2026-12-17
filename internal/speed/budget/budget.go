// Package budget is M-05a-min of package M-04a (brief M-04a R9-R11, D6-D10; M-05 3.2-3.4 in their
// smallest form): the admission of one speed test run against the [data_cap] caps and the box's
// daily limit, with the byte budget the engine gets, and the amount a run is counted with. It is
// pure: the settings, the usage counters and the link's facts come in, a verdict goes out. It
// opens no file and keeps no state; the refusal pause, the Ookla hour and the USB daily limit are
// not here (M-05).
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

// Facts are what is known of the link a run uses: its class for the cap's keys, and whether the
// link itself is metered (a mobile modem, a PPP link; M-05 3.3.1, round 2 M2).
type Facts struct {
	Class   Class
	Metered bool
}

// Origin says who started the run: a scheduled (automatic) run is admitted against every cap, a
// person's only against the metered-link decision (M-05 CR-1). A run started from the web page
// (package RT-WEB-2, owner question Q3) is admitted like a scheduled one, against every cap: a
// web session is weaker than root over ssh.
type Origin int

// The origins.
const (
	OriginScheduled Origin = iota
	OriginPerson
	OriginWeb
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
	decisionCap       = "cap"
	decisionUnlimited = "unlimited"
)

// bytesPerMB: a cap's MB are 10^6 bytes, as Python counts them (M-05 3.2.3).
const bytesPerMB = 1_000_000

// usbLineType is the connection type of a USB link (M-05 3.1.3): mobile, whatever the home line is.
const usbLineType = "fwa"

// meteredLineTypes are the declared [isp] connection types sold with a data volume (M-05 3.3.1).
func meteredLineTypes() map[string]bool { return map[string]bool{"fwa": true, "satellite": true} }

// The header factor (round 2, M1): the link's counter holds the headers the engine's payload
// count lacks, about 7 % for TCP over Ethernet; the budget leaves 10 %: MaxBytes = room x 10 / 11.
const headerNum, headerDen = 10, 11

// Input is what one admission looks at.
type Input struct {
	Origin   Origin
	Link     string // the interface the run uses
	Facts    Facts
	Settings speedconf.Settings
	// Usage is the store's counters in the windows of now, Trust which of its windows are whole.
	Usage speedstore.Usage
	Trust speedstore.UsageTrust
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
	lc := linkCap(in.Settings.DataCap, in.Facts.Class, metered(in))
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
	remaining := uint64(math.MaxUint64)
	for _, l := range limits {
		if !l.known {
			return Verdict{Reason: ReasonCountFailed}
		}
		if l.used >= l.limit {
			return Verdict{Reason: l.reason}
		}
		remaining = min(remaining, uint64(l.limit-l.used)) // #nosec G115 -- limit > used >= 0
	}
	return withBudget(Verdict{Remaining: remaining, Capped: true}, in.Overshoot)
}

// MinBudgetBytes is the smallest byte budget a run is admitted with (avoids starting a test
// with a tiny remainder such as a few hundred bytes).
const MinBudgetBytes uint64 = 512 << 10

// withBudget is the engine's byte budget: the room after the overshoot, less the header factor;
// nothing viable left is data_budget_reached (M-05 3.4.6, round 2 M1).
func withBudget(v Verdict, overshoot uint64) Verdict {
	if v.Remaining <= overshoot {
		v.Reason = speed.ReasonDataBudget
		return v
	}
	maxBytes := (v.Remaining - overshoot) / headerDen * headerNum
	if maxBytes < MinBudgetBytes {
		v.Reason = speed.ReasonDataBudget
		return v
	}
	v.Budget = speed.Budget{Decided: true, MaxBytes: maxBytes}
	return v
}

// limit is one cap that governs a scheduled run: its amount and what is used of it, in bytes,
// and whether its window was counted whole.
type limit struct {
	limit, used int64
	known       bool
	reason      speed.Reason
}

// capsOf lists the caps of a scheduled run: the link's period cap, the type cap of the link's
// line type, and the box's daily limit (M-05 3.3.2, 3.3.3, 3.4.4).
func capsOf(in Input, lc linkLimit) []limit {
	var out []limit
	period, day := in.Trust.PeriodKnown, in.Trust.DayKnown
	if lc.capMB > 0 {
		out = append(out, limit{limit: mbBytes(lc.capMB), used: linkPeriodBytes(in.Usage, in.Link), known: period, reason: ReasonCapReached})
	}
	if t, used, ok := typeCap(in, lc); ok {
		out = append(out, limit{limit: mbBytes(t), used: used, known: period, reason: ReasonCapReached})
	}
	if d := in.Settings.Speedtest.DailyDataLimitMB; d > 0 {
		out = append(out, limit{limit: int64(math.Ceil(d * bytesPerMB)), used: in.Usage.DayBytes, known: day, reason: ReasonDailyLimit})
	}
	return out
}

// typeCap is the by_type cap of the link's line type (M-05 3.3.3): fwa for a USB link, else the
// declared [isp] connection_type. It applies to a link whose decision is cap or that is not
// metered, never to one the person said is unlimited. The type's usage of a USB link is that
// link's; of the home line's type it is every link's (the counters keep no type, so the sum is
// the safe side).
func typeCap(in Input, lc linkLimit) (limitMB, used int64, ok bool) {
	if lc.unlimited {
		return 0, 0, false
	}
	decision, _ := decisionOf(in.Settings.DataCap, in.Facts.Class)
	if metered(in) && decision != decisionCap {
		return 0, 0, false
	}
	if in.Facts.Class == ClassUSB {
		t := in.Settings.DataCap.ByType[usbLineType]
		return t, linkPeriodBytes(in.Usage, in.Link), t > 0
	}
	lt := in.Settings.ISP.ConnectionType
	if lt == "" {
		return 0, 0, false
	}
	t := in.Settings.DataCap.ByType[lt]
	return t, in.Usage.PeriodBytes, t > 0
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

// linkLimit is the effective cap of a link (M-05 3.3.2): a number of MB (0: none), undecided, or
// unlimited by the person's decision.
type linkLimit struct {
	capMB     int64
	undecided bool
	unlimited bool
}

// metered says whether the run's link is metered (M-05 3.3.1, round 2 M2): a USB link, a link
// whose facts say so (a modem, a PPP link), or a home line declared as fwa or satellite.
func metered(in Input) bool {
	return in.Facts.Metered || in.Facts.Class == ClassUSB || meteredLineTypes()[in.Settings.ISP.ConnectionType]
}

// linkCap is the table of M-05 3.3.2.
func linkCap(dc speedconf.DataCap, c Class, isMetered bool) linkLimit {
	decision, number := decisionOf(dc, c)
	switch decision {
	case decisionCap:
		if number.Set {
			return linkLimit{capMB: number.Value}
		}
		return linkLimit{undecided: isMetered}
	case decisionUnlimited:
		return linkLimit{unlimited: true}
	default:
		return linkLimit{undecided: isMetered}
	}
}
