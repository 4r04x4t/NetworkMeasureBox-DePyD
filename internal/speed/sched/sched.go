// Package sched is the decision of the router's speed-test schedule (package M-04b, brief
// docs/briefs/M-04b.md R1-R5, R9, R11): what the settings make of the schedule, when a start is
// due, and what holds a due start back. It is pure: no clock, no goroutine, no file, no
// allocation. Times come in as durations on the caller's monotonic clock; the wall clock comes
// in only as the minute of the day, and only for a quiet window. internal/speed/runner drives
// it.
package sched

import (
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
)

// States of the schedule (status codes).
const (
	StateOff           = "off"            // [iperf] automated_enabled is false (the default)
	StateManual        = "manual"         // [speedtest] schedule_mode = manual
	StateNotConfigured = "not_configured" // no server
	StateRefused       = "refused"        // a schedule key's value was refused
	StateWaiting       = "waiting"
	StateRunning       = "running"
)

// ReasonConfigInvalid is the reason of StateRefused.
const ReasonConfigInvalid = "config_invalid"

// Hold is why a due start does not happen now (a reason code; "" is no hold).
type Hold string

// The holds. The first six are judged before a job is made, in this order; the others are why
// a job that was made reached no engine (the admission's and the runner's reasons; round 2, F3).
const (
	HoldNone        Hold = ""
	HoldClockUnsync Hold = "clock_unsynced"
	HoldQuietWindow Hold = "quiet_window"
	HoldLineDown    Hold = "line_down"
	HoldLineLosing  Hold = "line_losing"
	HoldLineUnknown Hold = "line_unknown"
	HoldBusy        Hold = "busy"
	HoldMetered     Hold = "metered_undecided"
	HoldCountFailed Hold = "data_count_failed"
	HoldCapReached  Hold = "cap_reached"
	HoldDailyLimit  Hold = "daily_limit_reached"
	HoldDataBudget  Hold = "data_budget_reached"
	HoldLinkMissing Hold = "link_missing"
	// HoldOther is every other reason of a job without an engine run (a name that is not
	// resolved, the cycle bound, a stop).
	HoldOther Hold = "other"
)

// The line states of the outage engine that are told apart (internal/probe/outage: LineUp,
// LineDown, LineLosing); every other text is unknown.
const (
	lineUp     = "up"
	lineDown   = "down"
	lineLosing = "losing"
)

const (
	defaultInterval = 60 * time.Minute
	maxIntervalMin  = 10080
	maxJitterPct    = 50
	percent         = 100
	minutesPerHour  = 60
)

// Recheck is how often a held start is tried again and the settings are looked at again (the
// retry period of scheduler.py@ad3758c:20); an interval shorter than it is its own period.
const Recheck = 5 * time.Minute

// FreshBoot is the time after the boot within which a start of the daemon may shorten its first
// wait by the stick's last run (brief M-04b R11, D6).
const FreshBoot = 10 * time.Minute

// NHolds is how many holds there are.
const NHolds = 13

// Holds lists every hold: the order of the skip counters.
func Holds() [NHolds]Hold {
	return [NHolds]Hold{HoldClockUnsync, HoldQuietWindow, HoldLineDown, HoldLineLosing, HoldLineUnknown, HoldBusy,
		HoldMetered, HoldCountFailed, HoldCapReached, HoldDailyLimit, HoldDataBudget, HoldLinkMissing, HoldOther}
}

// HoldOf is the hold of a reason code: itself when it is one of Holds, else HoldOther.
func HoldOf(reason string) Hold {
	for _, h := range Holds() {
		if string(h) == reason {
			return h
		}
	}
	return HoldOther
}

// Row reports whether a hold is recorded as a skipped row (at most hourly, the caller's): the
// line's and busy; a quiet window and an unsynced clock are states, not events (brief D7).
func (h Hold) Row() bool {
	return h == HoldLineDown || h == HoldLineLosing || h == HoldLineUnknown || h == HoldBusy
}

// Config is the schedule as the settings give it. It is comparable.
type Config struct {
	State string // StateOff, StateManual, StateNotConfigured, StateRefused or StateWaiting
	// Of StateRefused: Key is the refused key ("section.key"; "" for a line the reader dropped),
	// Issue the reader's code, Line the line of the file (0: not known).
	Key, Issue string
	Line       int
	Interval   time.Duration
	JitterPct  int
	Quiet      speedconf.Window
}

// scheduleKeys are the keys whose refused value stops the schedule (brief M-04b R1).
func scheduleKeys() [5][2]string {
	return [5][2]string{{"iperf", "automated_enabled"}, {"speedtest", "schedule_mode"}, {"speedtest", "iperf3_interval_min"},
		{"speedtest", "schedule_quiet"}, {"speedtest", "schedule_jitter_pct"}}
}

// refusing are the reader's codes of a refused value; an unknown key, a duplicate key or a
// dropped list item refuses nothing.
func refusing(code string) bool {
	switch code {
	case "type", "range", "enum", "items", "too_long", speedconf.CodeMultiline, speedconf.CodeNoRow:
		return true
	}
	return false
}

// ConfigOf reads the schedule from the settings; servers is how many servers a job would have.
// The schedule is refused, whatever the keys say, by a refused value of a schedule key (the
// reader put the default in its place, and a default the owner did not write is not run), by a
// value of any key of the reader's sections that went on over more lines (the lines it took may
// have been keys), and by a line anywhere in the file that the reader dropped or a header of one
// of its sections in another spelling (Settings.Lost: what stood there may have been a schedule
// key; round 2, F1).
func ConfigOf(s speedconf.Settings, servers int) Config {
	c := Config{Interval: IntervalOf(s.Speedtest.Iperf3IntervalMin), Quiet: s.Speedtest.ScheduleQuiet,
		JitterPct: int(min(max(s.Speedtest.ScheduleJitterPct, 0), maxJitterPct))}
	if is, bad := refusedBy(s); bad {
		c.State, c.Issue, c.Line = StateRefused, is.Code, is.Line
		if is.Key != "" {
			c.Key = is.Section + "." + is.Key
		}
		return c
	}
	switch {
	case !s.Iperf.AutomatedEnabled:
		c.State = StateOff
	case s.Speedtest.ScheduleMode != schema.SpeedtestScheduleModeScheduled:
		c.State = StateManual
	case servers <= 0:
		c.State = StateNotConfigured
	default:
		c.State = StateWaiting
	}
	return c
}

// refusedBy is the issue that refuses the schedule: a refused schedule key first (it names the
// key the owner must correct), then a continued value, then a dropped line.
func refusedBy(s speedconf.Settings) (speedconf.Issue, bool) {
	for _, is := range s.Issues {
		if refusing(is.Code) && scheduleKey(is) {
			return is, true
		}
	}
	for _, is := range s.Issues {
		if is.Code == speedconf.CodeMultiline {
			return is, true
		}
	}
	if s.Lost != nil {
		return speedconf.Issue{Section: s.Lost.Section, Line: s.Lost.Line, Code: s.Lost.Code}, true
	}
	return speedconf.Issue{}, false
}

func scheduleKey(is speedconf.Issue) bool {
	for _, k := range scheduleKeys() {
		if is.Section == k[0] && is.Key == k[1] {
			return true
		}
	}
	return false
}

// IntervalOf is the interval of iperf3_interval_min: 0 is the main schedule's hour (brief M-04a
// D2); a value outside the key's range cannot come from the reader and is the hour too.
func IntervalOf(minutes int64) time.Duration {
	if minutes <= 0 || minutes > maxIntervalMin {
		return defaultInterval
	}
	return time.Duration(minutes) * time.Minute
}

// The FNV-1a constants (64 bit), as hash/fnv has them.
const (
	fnvOffset uint64 = 14695981039346656037
	fnvPrime  uint64 = 1099511628211
)

// Jitter is the delay added to the n-th due time (brief M-04b R4): FNV-1a over the boot id's
// bytes and n as 8 big-endian bytes, modulo the largest jitter in whole seconds plus one. It is
// never negative and at most interval x pct / 100. It is not random and not secret: it spreads
// boxes that share a schedule and keeps one box from testing at a fixed phase.
func Jitter(boot string, n uint64, interval time.Duration, pct int) time.Duration {
	if pct <= 0 || interval <= 0 {
		return 0
	}
	span := uint64(interval/time.Second) * uint64(min(pct, maxJitterPct)) / percent // #nosec G115 -- both positive
	if span == 0 {
		return 0
	}
	h := fnvOffset
	for i := 0; i < len(boot); i++ {
		h = (h ^ uint64(boot[i])) * fnvPrime
	}
	for shift := 56; shift >= 0; shift -= 8 {
		h = (h ^ (n >> uint(shift) & 0xff)) * fnvPrime // #nosec G115 -- shift is 0..56
	}
	return time.Duration(h%(span+1)) * time.Second // #nosec G115 -- at most span, far below 2^63 ns
}

// Start is what is known at the daemon's start for the first wait (brief M-04b R11).
type Start struct {
	// Fresh: the daemon started within FreshBoot of the boot.
	Fresh bool
	// AgeKnown: the store holds a run, the clock is synced and the run is not in the future; Age
	// is then how long ago it was.
	AgeKnown bool
	Age      time.Duration
}

// FirstWait is the wait from the daemon's start to the first due time, before the jitter: one
// full interval, unless the start is fresh after a boot and the last run's age is known; then
// what is left of the interval, at least min(interval, FreshBoot).
func FirstWait(interval time.Duration, s Start) time.Duration {
	if !s.Fresh || !s.AgeKnown || s.Age < 0 {
		return interval
	}
	return min(interval, max(interval-s.Age, min(interval, FreshBoot)))
}

// Retry is the wait after a held start, and the longest sleep of the schedule.
func Retry(interval time.Duration) time.Duration {
	if interval > 0 && interval < Recheck {
		return interval
	}
	return Recheck
}

// Inputs are the facts of one evaluation of a due start.
type Inputs struct {
	// Line is the outage engine's line state (up, losing, down, unknown); anything but up holds.
	Line string
	// Busy: the measurement lock is held or a person's job waits.
	Busy bool
	// Synced: the kernel calls the wall clock synchronised. Minute is the local minute of the
	// day; both are looked at only when a quiet window is set.
	Synced bool
	Minute int
}

// Judge says what holds a due start back; HoldNone lets it start.
func Judge(c Config, in Inputs) Hold {
	if c.Quiet.Set {
		if !in.Synced {
			return HoldClockUnsync
		}
		if c.Quiet.Holds(in.Minute) {
			return HoldQuietWindow
		}
	}
	if h := JudgeLine(in.Line); h != HoldNone {
		return h
	}
	if in.Busy {
		return HoldBusy
	}
	return HoldNone
}

// JudgeLine is the line's part of Judge: only up lets a test start.
func JudgeLine(line string) Hold {
	switch line {
	case lineUp:
		return HoldNone
	case lineDown:
		return HoldLineDown
	case lineLosing:
		return HoldLineLosing
	}
	return HoldLineUnknown
}

// MinuteOf is the minute of the day of a local time.
func MinuteOf(t time.Time) int { return t.Hour()*minutesPerHour + t.Minute() }
