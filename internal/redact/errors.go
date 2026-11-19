package redact

import (
	"strconv"

	"nmb/platform"
)

// Codes of this package's errors (F-04c 3.4: codes, never values).
const (
	CodeTooManyNeedles    = "too_many_needles"
	CodeBuildFailed       = "build_failed"
	CodeNeedlesIncomplete = "needles_incomplete"
	CodeArgvSecret        = "argv_secret"
	CodeInvalid           = "invalid"
	CodeClosed            = "closed"
)

// Reasons of an argv_secret refusal.
const (
	ReasonNeedle           = "needle"
	ReasonShape            = "shape"
	ReasonScrubberNotReady = "scrubber_not_ready"
)

// Error is every error of this package: a code, a reason, and for argv_secret the tool id and
// the argument's index. It never holds a value.
type Error struct {
	Code   string
	Reason string
	Tool   platform.ToolID
	Index  int // argument index for argv_secret, else -1
}

func (e *Error) Error() string {
	s := "redact: " + e.Code
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}
	if e.Tool != "" {
		s += ": tool " + string(e.Tool) + " argument " + strconv.Itoa(e.Index)
	}
	return s
}

func newError(code, reason string) *Error { return &Error{Code: code, Reason: reason, Index: -1} }
