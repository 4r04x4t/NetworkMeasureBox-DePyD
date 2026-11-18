package statefile

import (
	"errors"
	"syscall"
)

// Reason says why an operation was refused. The first six are the states of a file that a
// strict read reports as "absent" (brief 3.11.4; O-F04-345); the others are refusals of a
// folder, a name, a rule or a step.
type Reason string

// The reasons.
const (
	ReasonMissing    Reason = "missing"     // no such name
	ReasonOversized  Reason = "oversized"   // larger than the row's max_bytes
	ReasonNotRegular Reason = "not_regular" // a link, a FIFO, a socket, a folder, a device, or more than one link
	ReasonWrongOwner Reason = "wrong_owner" // another owner than the expected one
	ReasonBadJSON    Reason = "bad_json"    // not one strict JSON value, or not of the reader's shape
	ReasonIO         Reason = "io"          // a system call failed
	ReasonBadName    Reason = "bad_name"    // not one name of the register's grammar
	ReasonBadRule    Reason = "bad_rule"    // a rule that cannot be met safely (a mode writable by others)
	ReasonBadFolder  Reason = "bad_folder"  // not a folder, or a folder of another owner, group or mode
	ReasonBadMode    Reason = "bad_mode"    // a written file whose owner, mode or group is not the rule's
	ReasonExists     Reason = "exists"      // the temporary name is taken (a planted entry)
	ReasonBusy       Reason = "busy"        // the folder's lock is held by another writer
	ReasonClosed     Reason = "closed"      // the folder descriptor was closed
)

// AbsentReasons lists the reasons a strict read reports as an absent file.
func AbsentReasons() []Reason {
	return []Reason{ReasonMissing, ReasonOversized, ReasonNotRegular, ReasonWrongOwner, ReasonBadJSON, ReasonIO}
}

// Error is the error of every operation: the operation, the folder label and name (never an
// absolute path), the reason, and the system error where one caused it.
type Error struct {
	Op     string
	File   string
	Reason Reason
	Err    error
}

func (e *Error) Error() string {
	s := "statefile " + e.Op + " " + e.File + ": " + string(e.Reason)
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// ReasonOf returns the reason of an error of this package, or "" for any other error.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// openReason maps the errno of an open of a name to a reason.
func openReason(err error) Reason {
	switch {
	case errors.Is(err, syscall.ENOENT):
		return ReasonMissing
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.ENOTDIR),
		errors.Is(err, syscall.EISDIR):
		return ReasonNotRegular
	case errors.Is(err, syscall.EEXIST):
		return ReasonExists
	}
	return ReasonIO
}
