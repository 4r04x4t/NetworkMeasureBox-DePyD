package budget

import (
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
)

// decisionOf is the decision and the number of [data_cap] for a link's class.
func decisionOf(dc speedconf.DataCap, c Class) (string, schema.OptInt) {
	switch c {
	case ClassWifi:
		return dc.DecisionWifi, dc.WifiMB
	case ClassUSB:
		return dc.DecisionUSB, dc.USBMB
	case ClassLAG:
		return dc.DecisionLAG, dc.LAGMB
	default:
		return dc.DecisionWired, dc.WiredMB
	}
}

// Counter is the interface delta of one run (M-05 3.2.2): Known false when fewer than two good
// samples were read, so there is no delta (never 0).
type Counter struct {
	Bytes uint64
	Known bool
}

// Count is the amount a run is counted with (M-05 3.2.2): the larger of the engine's payload
// bytes and the link's counter delta. The interface already holds the headers, so no factor is
// added; the engine's figure is the floor when the counter could not be read or was reset.
func Count(engineBytes uint64, c Counter) uint64 {
	if c.Known && c.Bytes > engineBytes {
		return c.Bytes
	}
	return engineBytes
}

// Sampler sums the non-negative deltas of a link's rx+tx byte counter: a value below the last
// one is a reset (or another device of the same name) and starts a new delta, the bytes between
// the last good sample and the reset being covered by the engine's figure; a failed read keeps
// the last good sample (M-05 3.2.2: never 0). It is not safe for concurrent use.
type Sampler struct {
	last, sum uint64
	good      int
	resets    int
}

// Add takes one sample; ok false is a failed read.
func (s *Sampler) Add(v uint64, ok bool) {
	if !ok {
		return
	}
	if s.good > 0 {
		if v >= s.last {
			s.sum += v - s.last
		} else {
			s.resets++
		}
	}
	s.last = v
	s.good++
}

// Counter is the delta so far.
func (s *Sampler) Counter() Counter { return Counter{Bytes: s.sum, Known: s.good >= 2} }

// Resets is how many resets were seen.
func (s *Sampler) Resets() int { return s.resets }
