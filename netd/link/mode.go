package link

import (
	"time"

	"nmb/internal/clock"
)

// Debounce is how long a candidate mode must stay unchanged before it is ready (brief 3.9).
const Debounce = 4 * time.Second

// ModeIn is the precedence input (REQ-RM-0190).
type ModeIn struct {
	Override    string // manual override
	Fixed       string // a fixed mode
	Passthrough bool   // LAN passthrough or link aggregation
	Auto        func() (string, error)
	Current     string
}

// Candidate is ModeCandidate's answer for N-03.
type Candidate struct {
	Mode   string
	Reason string
	Ready  bool
}

// ModeCandidate debounces the mode choice on Mono (KF-0052).
type ModeCandidate struct {
	mode  string
	since clock.Mono
}

// Step decides the candidate at now.
func (m *ModeCandidate) Step(in ModeIn, now clock.Mono) Candidate {
	mode, reason := decide(in)
	if mode != m.mode || m.since.IsZero() {
		m.mode, m.since = mode, now
	}
	return Candidate{Mode: mode, Reason: reason, Ready: now.Sub(m.since) >= Debounce}
}

func decide(in ModeIn) (string, string) {
	switch {
	case in.Override != "":
		return in.Override, "override"
	case in.Fixed != "":
		return in.Fixed, "fixed"
	case in.Passthrough:
		return ModeStandalone, "passthrough"
	case in.Auto == nil:
		return keep(in.Current), "no_policy"
	}
	mode, err := in.Auto()
	if err != nil || mode == "" {
		return keep(in.Current), "auto_failed"
	}
	return mode, "auto"
}

func keep(cur string) string {
	if cur == "" {
		return ModeStandalone
	}
	return cur
}
