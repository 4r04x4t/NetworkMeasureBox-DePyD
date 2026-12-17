//go:build !router

package status

import "nmb/internal/probe/outage"

// line (A1, S02-R04): {state: up|down|losing|unknown, since_ts}. since_ts is the wall ms of
// the poll that saw the state change; null while the state has been unknown since the start.
// A first known state counts as a change at the poll that sees it.

type lineMember struct {
	State   string `json:"state"`
	SinceTS *int64 `json:"since_ts"`
}

// lineTracker keeps the last state and when it changed.
type lineTracker struct {
	state string
	since int64
	known bool // since holds a time
}

// lineCode is the state as a code of A1; anything else (no engine, a code this build does not
// know) is unknown.
func lineCode(s string) string {
	switch s {
	case outage.LineUp, outage.LineDown, outage.LineLosing:
		return s
	}
	return outage.LineUnknown
}

// observe takes the state at wall ms and gives it as a code, seeding the initial known state's
// since timestamp from initial when available.
func (l *lineTracker) observe(raw string, wall int64, initial func(string, int64) (int64, bool)) string {
	s := lineCode(raw)
	if l.state == s && l.state != "" {
		return s
	}
	l.state = s
	if s == outage.LineUnknown && !l.known {
		return s
	}
	since := wall
	if !l.known && s != outage.LineUnknown && initial != nil {
		if prev, ok := initial(s, wall); ok && prev > 0 && prev <= wall {
			since = prev
		}
	}
	l.since, l.known = since, true
	return s
}

// member is the line member now.
func (l *lineTracker) member() lineMember {
	m := lineMember{State: l.state}
	if m.State == "" {
		m.State = outage.LineUnknown
	}
	if l.known {
		t := l.since
		m.SinceTS = &t
	}
	return m
}
