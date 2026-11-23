package speedstore

import (
	"slices"
	"time"

	"nmb/internal/netx"
)

// The usage counters (brief SPD-1 R17, D8): bytes the speed tests moved, per UTC day and per
// [data_cap] period, in total and per link. M-05 will decide with them; here they are counted.

// UsageFormat is the file's format member.
const UsageFormat = "nmb-speed-usage/1"

// maxUsageLinks bounds the links of the file (a router has few uplinks).
const maxUsageLinks = 8

// syncedFloor is the earliest wall time counted into a period: before it the clock has not
// been set since boot (the board has no RTC), and the bytes go to UnsyncedBytes (D8).
func syncedFloor() time.Time { return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) }

// Period is the [data_cap] period the counters follow.
type Period struct {
	Kind     string // "day" or "month"
	ResetDay int    // 1..28, the first day of a month period
}

// LinkUsage is one link's counters.
type LinkUsage struct {
	Link        string `json:"link"`
	DayBytes    int64  `json:"day_bytes"`
	PeriodBytes int64  `json:"period_bytes"`
}

// Usage is the state file usage.json.
type Usage struct {
	Format        string      `json:"format"`
	DayStartTS    int64       `json:"day_start_ts"`
	DayBytes      int64       `json:"day_bytes"`
	Period        string      `json:"period"`
	PeriodStartTS int64       `json:"period_start_ts"`
	PeriodBytes   int64       `json:"period_bytes"`
	UnsyncedBytes int64       `json:"unsynced_bytes"`
	Links         []LinkUsage `json:"links"`
	UpdatedTS     int64       `json:"updated_ts"`
}

// dayStart is 00:00 UTC of now's day.
func dayStart(now time.Time) time.Time {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// periodStart is the start of the period now is in: the day, or the last reset day of a month.
func periodStart(now time.Time, p Period) time.Time {
	if p.Kind != "month" {
		return dayStart(now)
	}
	reset := min(max(p.ResetDay, 1), 28)
	y, m, d := now.UTC().Date()
	if d < reset {
		m--
	}
	return time.Date(y, m, reset, 0, 0, 0, 0, time.UTC)
}

// add counts bytes moved over link at now. The windows roll first: a counter of a window that
// has ended starts at 0 again. A wall time before syncedFloor is counted as unsynced only.
func (u *Usage) add(link string, bytes int64, now time.Time, p Period) {
	u.Format = UsageFormat
	u.UpdatedTS = now.UnixMilli()
	if now.Before(syncedFloor()) {
		u.UnsyncedBytes += bytes
		return
	}
	u.roll(now, p)
	u.DayBytes += bytes
	u.PeriodBytes += bytes
	i := slices.IndexFunc(u.Links, func(l LinkUsage) bool { return l.Link == link })
	if i < 0 {
		if len(u.Links) >= maxUsageLinks {
			return // the totals hold it; a ninth link has no row of its own
		}
		u.Links = append(u.Links, LinkUsage{Link: link})
		i = len(u.Links) - 1
	}
	u.Links[i].DayBytes += bytes
	u.Links[i].PeriodBytes += bytes
}

// maxAhead is how far a stored window may lie ahead of the clock before it is taken for a wrong
// step forward (round 3, N2).
const maxAhead = 24 * time.Hour

// roll starts the windows that now is past. Windows only move forward (round 2, F3): a wall clock
// stepped back (NTP after a fast clock) keeps the current day and period and counts into them, so
// nothing counted is lost. One exception (round 3, N2): a window that starts more than a day after
// now came from a wrong step forward (to 2030, then back); it is moved back to the window that
// holds now, and its counts go with it (added into that window, never dropped). A change of the
// period's kind starts the period afresh.
func (u *Usage) roll(now time.Time, p Period) {
	ahead := now.Add(maxAhead).UnixMilli()
	ds := dayStart(now).UnixMilli()
	switch {
	case ds > u.DayStartTS:
		u.DayStartTS, u.DayBytes = ds, 0
		for i := range u.Links {
			u.Links[i].DayBytes = 0
		}
	case u.DayStartTS > ahead:
		u.DayStartTS = ds
	}
	ps := periodStart(now, p).UnixMilli()
	switch {
	case ps > u.PeriodStartTS || u.Period != p.Kind:
		u.Period, u.PeriodStartTS, u.PeriodBytes = p.Kind, ps, 0
		for i := range u.Links {
			u.Links[i].PeriodBytes = 0
		}
	case u.PeriodStartTS > ahead:
		u.PeriodStartTS = ps
	}
}

// merge adds the counters of o (the run folder's, of this boot) to u (the stick's), in the
// windows of now: a window o counted in that has ended since adds nothing.
func (u *Usage) merge(o Usage, now time.Time, p Period) {
	u.UnsyncedBytes += o.UnsyncedBytes
	if now.Before(syncedFloor()) {
		return
	}
	u.roll(now, p)
	o.roll(now, p)
	u.Format, u.UpdatedTS = UsageFormat, now.UnixMilli()
	u.DayBytes += o.DayBytes
	u.PeriodBytes += o.PeriodBytes
	for _, l := range o.Links {
		i := slices.IndexFunc(u.Links, func(x LinkUsage) bool { return x.Link == l.Link })
		switch {
		case i >= 0:
			u.Links[i].DayBytes += l.DayBytes
			u.Links[i].PeriodBytes += l.PeriodBytes
		case len(u.Links) < maxUsageLinks:
			u.Links = append(u.Links, l)
		}
	}
}

// valid: a file read back has the format and sane numbers.
func (u Usage) valid() bool {
	if u.Format != UsageFormat || u.DayBytes < 0 || u.PeriodBytes < 0 || u.UnsyncedBytes < 0 || len(u.Links) > maxUsageLinks {
		return false
	}
	for _, l := range u.Links {
		if l.DayBytes < 0 || l.PeriodBytes < 0 || !netx.ValidLink(l.Link) {
			return false
		}
	}
	return u.Period == "" || u.Period == "day" || u.Period == "month"
}
