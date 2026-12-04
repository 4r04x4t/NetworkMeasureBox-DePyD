package uplink

import (
	"time"

	"nmb/internal/clock"
)

// Hysteresis is how many checks in a row decide a switch: Python's 3 failed checks to move to
// WAN2 and 3 good ones to move back (netd/modes.py check_wan_failover).
const Hysteresis = 3

// Health of a link as its own bound echo check saw it.
const (
	HealthUnknown = "unknown" // not checked yet, or the check could not be made
	HealthOK      = "ok"
	HealthFailing = "failing"
)

// Failover states for the status.
const (
	FailoverOff     = "off"       // wan_mode is not failover, or no backup is set
	FailoverStandby = "standby"   // on the primary WAN, the backup waits
	FailoverActive  = "on_backup" // the default route goes through the backup WAN
)

// Event is what an observation asks the caller to do.
type Event int

// The events.
const (
	EventNone     Event = iota
	EventFailover       // put the failover default route on the backup
	EventRestore        // remove it again
)

// MinInterval is the shortest time between two checks.
const MinInterval = time.Second

// Interval is the time between checks: a third of failover_timeout_sec, so that the 3 failed
// checks of the hysteresis take about that long; never below MinInterval.
func Interval(timeout time.Duration) time.Duration {
	return max(timeout/Hysteresis, MinInterval)
}

// Machine is the failover state machine of one primary and one backup WAN. It holds no clock
// and no socket: the caller gives it the time and each check's result. Not safe for concurrent
// use (netd calls it from its one event loop).
type Machine struct {
	next     clock.Mono
	fails    int
	oks      int
	onBackup bool
	since    clock.Mono
}

// Due reports whether a check is due at now; the first call is always due.
func (m *Machine) Due(now clock.Mono) bool { return m.next.IsZero() || !now.Before(m.next) }

// Observe takes the result of one check of the primary (primaryOK) and whether the backup is
// usable (it has a gateway and its own check did not fail), and schedules the next check after
// interval. The failover needs Hysteresis failed checks in a row and a usable backup; the way
// back needs Hysteresis good checks in a row.
func (m *Machine) Observe(now clock.Mono, interval time.Duration, primaryOK, backupUsable bool) Event {
	m.next = now.Add(interval)
	if primaryOK {
		m.fails, m.oks = 0, m.oks+1
	} else {
		m.fails, m.oks = m.fails+1, 0
	}
	switch {
	case !m.onBackup && m.fails >= Hysteresis && backupUsable:
		m.onBackup, m.since = true, now
		return EventFailover
	case m.onBackup && m.oks >= Hysteresis:
		m.onBackup, m.since = false, now
		return EventRestore
	}
	return EventNone
}

// Resume starts the machine on the backup: netd restarted while its failover route was in place.
func (m *Machine) Resume(now clock.Mono) { m.onBackup, m.since = true, now }

// Reset forgets the counts and the schedule (failover was switched off or the links changed);
// the caller removes the failover route first.
func (m *Machine) Reset() { *m = Machine{} }

// OnBackup reports whether the failover route is in place.
func (m *Machine) OnBackup() bool { return m.onBackup }

// Since is when the last switch happened (zero: none since start).
func (m *Machine) Since() clock.Mono { return m.since }

// Health is the primary's health as the counts say.
func (m *Machine) Health() string {
	switch {
	case m.fails > 0:
		return HealthFailing
	case m.oks > 0:
		return HealthOK
	}
	return HealthUnknown
}
