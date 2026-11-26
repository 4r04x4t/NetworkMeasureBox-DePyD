package routerd

import (
	"strconv"
	"time"

	"nmb/internal/status"
)

// The outage engine's members of the status record (outage.go; brief M-02a R19).

// outageMembers are the engine's members of the status record: line (up, losing, down or
// unknown), outage_current (start, cause, the lost probes so far), outage_last (start,
// duration, cause, and how it ended when no answer ended it), outages_today (the outages and
// the loss episodes of the day: since the daemon's start or the last midnight that passed),
// outage_store (usb or memory), and when not 0 outage_write_errors, outage_gaps (how often
// the probe stopped observing: a gap of a target, or an outage ended for want of a measurement)
// and outage_unordered (results that could not be counted in send order: outage.Counts).
func (dm *daemon) outageMembers() []status.Member {
	ow := dm.outage
	if ow == nil {
		return nil
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	m := []status.Member{{Name: "line", Value: ow.det.LineState(dm.clock.Mono())}}
	add := func(name string, v any) { m = append(m, status.Member{Name: name, Value: v}) }
	if row, open := ow.det.Open(); open {
		add("outage_current", string(labelled(append(stamp(nil, row.StartTS), ' '), []string{row.Cause + " lost_timeout", "lost_unsendable"},
			[]uint64{uint64(max(row.LostTimeout, 0)), uint64(max(row.LostUnsendable, 0))}))) // #nosec G115 -- counts, not negative
	}
	if ow.hasLast {
		b := strconv.AppendInt(append(stamp(nil, ow.last.StartTS), ' '), ow.last.DurationMs, 10)
		b = append(append(b, " ms "...), ow.last.Cause...)
		if ow.last.End != "" {
			b = append(append(b, ' '), ow.last.End...)
		}
		add("outage_last", string(b))
	}
	c := ow.det.Counts()
	b := labelled(nil, []string{"outages", "line_macro", "line_micro", "target_macro", "target_micro"},
		[]uint64{c.Outages - ow.base.Outages, c.LineMacro - ow.base.LineMacro, c.LineMicro - ow.base.LineMicro,
			c.TargetMacro - ow.base.TargetMacro, c.TargetMicro - ow.base.TargetMicro})
	now := dm.clock.Mono()
	add("outages_today", string(stamp(append(b, " since "...), dm.clock.Wall().UnixMilli()-now.Sub(ow.begin).Milliseconds())))
	add("outage_store", ow.store)
	if ow.failed > 0 {
		add("outage_write_errors", int64(min(ow.failed, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
	}
	if ow.unwritten > 0 {
		add("outage_unwritten", int64(min(ow.unwritten, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
	}
	if c.Gaps > 0 {
		add("outage_gaps", int64(min(c.Gaps, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
	}
	if c.Unordered > 0 {
		add("outage_unordered", int64(min(c.Unordered, maxFigure))) // #nosec G115 -- capped at 2^53 - 1
	}
	return m
}

// stamp appends a wall time in ms as RFC 3339 UTC, to the second.
func stamp(b []byte, ms int64) []byte { return time.UnixMilli(ms).UTC().AppendFormat(b, time.RFC3339) }
