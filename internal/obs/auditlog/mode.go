package auditlog

import (
	"context"
	"errors"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/obs/remote"
)

// Maintenance mode's start and end (F-04c 3.8.3): the mode starts only after a check record
// was confirmed by the off-device target within CheckWait; it ends with remote_lost when the
// target refused the stream or nothing was delivered for LostAfter.

// Refusal codes of a start (F-04c 3.8.3 point 1; F-04e maint.set 409).
const (
	CodeNoRemoteTarget    = "maint_no_remote_target"
	CodeRemoteUnreachable = "maint_remote_unreachable"
	ReasonRemoteLost      = "remote_lost"
	ReasonOwner           = "owner"
)

// Times of the rule (F-04c 3.8.3 †).
const (
	CheckWait = 10 * time.Second
	LostAfter = 5 * time.Minute
)

// Refused is a start the rule refused; Code is one of the codes above.
type Refused struct{ Code string }

func (e *Refused) Error() string { return "auditlog: maintenance refused: " + e.Code }

// Confirmer is the remote sink's confirmation (remote.Sink.WaitDelivered).
type Confirmer interface {
	Remote
	WaitDelivered(ctx context.Context, seq int64) (remote.Delivery, error)
}

// Mode is maintenance mode over one chain.
type Mode struct {
	log    *Log
	remote func() Confirmer
	mu     sync.Mutex
	on     bool
}

// NewMode makes the mode, off.
func NewMode(l *Log, r func() Confirmer) *Mode { return &Mode{log: l, remote: r} }

// On reports whether the mode is on.
func (m *Mode) On() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on
}

// Start writes a check record, waits up to CheckWait for the target's confirmation of it, and
// only then writes maintenance_on. vals are the maintenance_on values (until_ts,
// remote_target_sha256).
func (m *Mode) Start(ctx context.Context, actor, kind string, vals map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.on {
		return nil
	}
	r := m.target()
	if r == nil || !r.AuditFacts().TargetSet {
		return &Refused{Code: CodeNoRemoteTarget}
	}
	if f := r.AuditFacts(); !f.Usable || f.Lost {
		return &Refused{Code: CodeRemoteUnreachable}
	}
	w, err := m.log.Append(Entry{Actor: actor, ActorKind: kind, Action: ActionCheck, Values: map[string]any{"result": "ok"}}, false)
	if err != nil {
		return err
	}
	if w.Sent != nil {
		return &Refused{Code: CodeRemoteUnreachable}
	}
	wctx, cancel := m.log.d.Clock.WithTimeout(ctx, CheckWait)
	defer cancel()
	if _, err := r.WaitDelivered(wctx, w.Seq); err != nil {
		return &Refused{Code: CodeRemoteUnreachable}
	}
	if _, err := m.log.Append(Entry{Actor: actor, ActorKind: kind, Action: ActionMaintenanceOn, Values: vals}, false); err != nil {
		return err
	}
	m.on = true
	return nil
}

// Stop writes maintenance_off with the reason, as the closing record of the mode.
func (m *Mode) Stop(actor, kind, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopLocked(actor, kind, reason)
}

func (m *Mode) stopLocked(actor, kind, reason string) error {
	if !m.on {
		return nil
	}
	_, err := m.log.Append(Entry{Actor: actor, ActorKind: kind, Action: ActionMaintenanceOff,
		Values: map[string]any{"reason": reason}}, true)
	if err != nil && !errors.Is(err, ErrClosed) {
		return err
	}
	m.on = false
	return nil
}

// Watch ends the mode with remote_lost when the target refused the stream or a record has waited
// LostAfter unconfirmed (the caller runs it about every half minute).
func (m *Mode) Watch() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.on {
		return nil
	}
	r := m.target()
	lost := r == nil
	if r != nil {
		f := r.AuditFacts()
		now, _ := m.log.d.Clock.Boot()
		lost = f.Lost || !f.Usable || f.UndeliveredSince != nil && waited(*f.UndeliveredSince, now)
	}
	if !lost {
		return nil
	}
	return m.stopLocked(KindBox, KindBox, ReasonRemoteLost)
}

// waited: a record queued at since has waited LostAfter or more by now.
func waited(since, now clock.BootStamp) bool {
	d, ok := clock.Age(since, now)
	return ok && d >= LostAfter
}

func (m *Mode) target() Confirmer {
	if m.remote == nil {
		return nil
	}
	return m.remote()
}
