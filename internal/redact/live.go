package redact

import (
	"errors"
	"sync"
	"sync/atomic"

	"nmb/platform"
)

// WithheldText is C-03's fixed text that a Live writes instead of any input while it holds no
// scrubber (C-03@cde5573 3.1.6; brief 5.2).
const WithheldText = "withheld: no scrubber"

// Reasons of the event secrets_scrubber_withheld (code list scrubber_fault).
const (
	FaultTooManyNeedles = "too_many_needles"
	FaultBuildFailed    = "build_failed"
)

// Live is a component's scrubber, rebuilt on every settings change or holder set (5.2). Before
// its first build and after any failed rebuild it is withheld: Scrub gives only WithheldText,
// CheckArgv refuses, Ready is false; the old scrubber is never kept, since it lacks the needles
// of the new values. RefusedName works in every state.
type Live struct {
	profile  Profile
	opts     []Option
	cur      atomic.Pointer[Scrubber]
	withheld func(reason string)
	mu       sync.Mutex
	reported bool
}

// NewLive returns a withheld Live. withheld is called once per entry into the withheld state
// by a failed build, with a reason of scrubber_fault (the event secrets_scrubber_withheld;
// codes only); it may be nil.
func NewLive(p Profile, withheld func(reason string), opts ...Option) *Live {
	return &Live{profile: p, opts: opts, withheld: withheld}
}

// Rebuild builds a new scrubber from the needles. On failure the Live is withheld.
func (l *Live) Rebuild(needles Needles) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := BuildScrubber(l.profile, needles, l.opts...)
	if err != nil {
		l.cur.Store(nil)
		if !l.reported && l.withheld != nil {
			l.withheld(faultOf(err))
		}
		l.reported = true
		return err
	}
	l.cur.Store(s)
	l.reported = false
	return nil
}

func faultOf(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Code == CodeTooManyNeedles {
		return FaultTooManyNeedles
	}
	return FaultBuildFailed
}

// Ready reports whether a scrubber is built.
func (l *Live) Ready() bool { return l.cur.Load() != nil }

// Scrubber returns the current scrubber, or nil while withheld.
func (l *Live) Scrubber() *Scrubber { return l.cur.Load() }

// Scrub scrubs with the current scrubber; while withheld a non-empty input gives exactly
// WithheldText and never a byte of the input.
func (l *Live) Scrub(dst, src []byte) []byte {
	s := l.cur.Load()
	if s == nil {
		if len(src) == 0 {
			return dst
		}
		return append(dst, WithheldText...)
	}
	return s.Scrub(dst, src)
}

// RefusedName is the name refusal; it reads only the compiled name tables.
func (l *Live) RefusedName(name string) bool { return RefusedName(name) }

// CheckArgv is the argv guard (5.7); while withheld every argument vector is refused.
func (l *Live) CheckArgv(tool platform.ToolID, argv []string) error {
	s := l.cur.Load()
	if s == nil {
		return &Error{Code: CodeArgvSecret, Reason: ReasonScrubberNotReady, Tool: tool, Index: -1}
	}
	return s.CheckArgv(tool, argv)
}
