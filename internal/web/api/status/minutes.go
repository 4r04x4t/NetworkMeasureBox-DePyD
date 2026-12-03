//go:build !router

package status

import (
	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/outage"
	"nmb/internal/report/figures"
)

// The minute rows of the last 24 h (brief 5.1, P4): the view takes each target's latest
// finished minute from the probe once a second (a minute stays the latest for 60 s, so none is
// missed while Run runs) and keeps them in memory. They start empty at each start of the
// daemon; C-02's minute table replaces this feed (S-02x).

// The targets are fixed at the probe's start (a new list needs a restart of nmbd), so the ring
// keys a target by its index in the probe's list (id = index + 1).

const (
	minuteMs   = 60_000
	maxTargets = engine.MaxTargets
	// maxMinutes bounds the ring: one day of minutes of every target the probe allows, 1,441 x
	// 16 rows of 96 bytes (figures.Minute on 64-bit), about 2.2 MB at most.
	maxMinutes = (windowMs/minuteMs + 1) * maxTargets
	// Outage list reads: routerd's page size (MaxOutageRows) and a bound on pages.
	outagePageRows = 64
	maxOutagePages = 64
)

// minuteRing holds the collected minutes, oldest first.
type minuteRing struct {
	rows []figures.Minute
	last []int64 // per target index: the newest minute (wall ms / 60000) taken
}

// collect takes the new finished minutes with a sent request (a minute without samples has no
// row, as the recorder's files) and drops what fell out of the 24-h window.
func (r *minuteRing) collect(ts []engine.TargetReading, wall int64) {
	for i := range ts {
		if i >= maxTargets {
			break
		}
		for len(r.last) <= i {
			r.last = append(r.last, -1)
		}
		t := &ts[i]
		if !t.HasLast || t.Last.Sent <= 0 || t.Last.Minute <= r.last[i] {
			continue
		}
		r.last[i] = t.Last.Minute
		r.rows = append(r.rows, minuteRow(int64(i)+1, t.Last))
	}
	cut := 0
	for cut < len(r.rows) && (r.rows[cut].TS < wall-windowMs-minuteMs || len(r.rows)-cut > maxMinutes) {
		cut++
	}
	if cut > 0 {
		r.rows = append(r.rows[:0], r.rows[cut:]...)
	}
}

// window is a copy of the rows from start on (figures.Compute keeps none of it).
func (r *minuteRing) window(start int64) []figures.Minute {
	out := make([]figures.Minute, 0, len(r.rows))
	for _, m := range r.rows {
		if m.TS >= start-minuteMs {
			out = append(out, m)
		}
	}
	return out
}

// minuteRow is a probe summary as a figures minute (times in µs).
func minuteRow(id int64, s minute.Summary) figures.Minute {
	m := figures.Minute{Target: id, TS: s.Minute * minuteMs, Sent: int64(s.Sent), Lost: int64(s.Lost)}
	if s.HasRTT {
		m.RTTMin = figures.Opt[int64]{V: int64(s.Min), OK: true}
		m.RTTAvg = figures.Opt[int64]{V: int64(s.Avg), OK: true}
		m.RTTMax = figures.Opt[int64]{V: int64(s.Max), OK: true}
	}
	if s.HasJitter {
		m.Jitter = figures.Opt[int64]{V: int64(s.Jitter), OK: true}
	}
	return m
}

// readOutages reads routerd's outage list (bounded) and keeps the rows that reach into the
// window; the open outage is kept as it is. partial: the list is full (routerd keeps the
// newest outagePageRows closed rows) and its oldest row still reaches into the window, so
// older outages of the window may have been dropped: the outage figures would undercount.
func readOutages(read OutageReader, start int64) (out []outage.Row, partial bool) {
	closed := 0
	oldestEnd := int64(-1)
	after := int64(0)
	for range maxOutagePages {
		p := read(after, outagePageRows)
		moved := false
		for _, row := range p.Rows {
			if row.ID <= after {
				continue
			}
			after, moved = row.ID, true
			if closed == 0 {
				oldestEnd = row.EndTS
			}
			closed++
			if row.EndTS == 0 || row.EndTS >= start {
				out = append(out, row)
			}
		}
		if p.Open != nil {
			out = append(out, *p.Open)
		}
		if !p.More || !moved {
			break
		}
	}
	return out, closed >= outagePageRows && (oldestEnd == 0 || oldestEnd >= start)
}
