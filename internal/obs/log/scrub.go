package log

import "sync/atomic"

// Scrubber is C-04's scrubber in the terms this package consumes (brief 3.1.6; O-F04-295,
// O-F04-323): Scrub masks secrets and personal data in raw text (profile "log"), RefusedName says
// whether a field or parameter name is on C-04's secret or personal list. P-10's wiring injects
// C-04's redact.Live; this package holds no list of its own and no default implementation, and
// loglint refuses any implementation outside C-04 and test code, so no build can ship a
// pass-through.
type Scrubber interface {
	Scrub(dst, src []byte) []byte
	RefusedName(name string) bool
}

// withheldMsg replaces msg while no scrubber is installed (fail closed).
const withheldMsg = "withheld: no scrubber"

// scrubSlot holds the scrubber of a Core; it is replaced when C-04 rebuilds redact.Live after a
// configuration change.
type scrubSlot struct{ p atomic.Pointer[scrubBox] }

type scrubBox struct{ s Scrubber }

func (s *scrubSlot) set(sc Scrubber) {
	if sc == nil {
		s.p.Store(nil)
		return
	}
	s.p.Store(&scrubBox{s: sc})
}

func (s *scrubSlot) get() Scrubber {
	b := s.p.Load()
	if b == nil {
		return nil
	}
	return b.s
}

// textScrub is the scrubbing of one line's free text: once per field, outside every lock
// (brief 3.1.6), counting the fields left out while no scrubber is installed.
type textScrub struct {
	s        Scrubber
	withheld int
	buf      []byte
}

// text scrubs one free-text value and returns it, or false when it must be left out.
func (t *textScrub) text(raw string) (string, bool) {
	if t.s == nil {
		t.withheld++
		return "", false
	}
	t.buf = t.s.Scrub(t.buf[:0], []byte(raw))
	return string(t.buf), true
}

// refused reports whether a field name is on C-04's list. Without a scrubber no name is refused
// by the list, because every free-text value is withheld anyway and codes and numbers carry no
// secret.
func (t *textScrub) refused(name string) bool { return t.s != nil && t.s.RefusedName(name) }
