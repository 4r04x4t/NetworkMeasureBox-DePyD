//go:build !router

package sysact

// System is what the helper does on the machine; the real one is Machine, tests use a fake.
type System interface {
	Loaded(unit string) bool
	Restart(unit string) error
	Reboot() error
	Tasks() ([]Task, error)
	Journal(unit string, lines int) ([]Line, error)
	Updates() (Updates, error)
	OoklaInstall() error  // the fixed install unit, then nmb-ookla.service enabled and started
	OoklaWithdraw() error // nmb-ookla.service stopped and disabled, then the fixed withdraw unit
}

// Store keeps the helper's files.
type Store interface {
	LastID() string
	SetLastID(id string) error
	Save(r Result) error
}

// Applier handles one request.
type Applier struct {
	Sys   System
	Store Store
	Now   func() int64
}

// Run handles the request bytes. A request already handled (same id) is not done again; nil or
// unreadable bytes do nothing. The result is saved before a reboot starts.
func (a *Applier) Run(b []byte) (Result, bool) {
	if b == nil {
		return Result{}, false
	}
	w, err := ParseWant(b)
	if err != nil {
		return Result{}, false // nothing to name the result after; the page times out
	}
	if w.ID == a.Store.LastID() {
		return Result{}, false
	}
	if err := a.Store.SetLastID(w.ID); err != nil {
		return Result{}, false // fail closed: without the record a re-trigger could repeat it
	}
	r := Result{ID: w.ID, Action: w.Action, Unit: w.Unit, Done: a.Now()}
	now := a.Now()
	switch {
	case now-w.At > MaxAgeS || w.At-now > MaxAgeS:
		r.Outcome, r.Reason = OutStale, "too_old"
	default:
		a.do(w, &r)
	}
	if r.Action == ActReboot && r.Outcome == OutRebooting {
		return r, true // saved inside do, before the reboot
	}
	_ = a.Store.Save(r)
	return r, true
}

func (a *Applier) do(w Want, r *Result) {
	r.Outcome = OutOK
	var err error
	switch w.Action {
	case ActReboot:
		r.Outcome = OutRebooting
		if err = a.Store.Save(*r); err == nil {
			err = a.Sys.Reboot()
		}
	case ActRestart:
		err = a.restart(w.Unit, r)
	case ActTasks:
		r.Tasks, err = a.Sys.Tasks()
	case ActJournal:
		r.Journal, err = a.Sys.Journal(w.Unit, w.Lines)
	case ActUpdates:
		var u Updates
		u, err = a.Sys.Updates()
		r.Updates = &u
	case ActOoklaInstall:
		err = a.Sys.OoklaInstall()
	case ActOoklaWithdraw:
		err = a.Sys.OoklaWithdraw()
	}
	if err != nil {
		r.Outcome, r.Reason = OutFailed, "action_failed"
	}
}

// restart restarts the unit or, for UnitAll, every installed unit of the allow list.
func (a *Applier) restart(unit string, r *Result) error {
	units := []string{unit}
	if unit == UnitAll {
		units = units[:0]
		for _, u := range Units {
			if a.Sys.Loaded(u) {
				units = append(units, u)
			}
		}
	}
	for _, u := range units {
		if !RestartUnitOK(u) || u == UnitAll { // the allow list again, right before the call
			return ErrWant
		}
		if !a.Sys.Loaded(u) {
			r.Outcome, r.Reason = OutRefused, "not_installed"
			return nil
		}
		if err := a.Sys.Restart(u); err != nil {
			return err
		}
		r.Units = append(r.Units, u)
	}
	return nil
}
