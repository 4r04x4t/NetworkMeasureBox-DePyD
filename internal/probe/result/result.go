// Package result is the probe's per-request outcome (package M-02a, brief docs/briefs/M-02a.md
// M02A-R1): what M-01's engine hands to whoever watches the line, one value per due request at
// the moment its outcome is known. Types only, so that a pure reader (internal/probe/outage)
// imports nothing of the sockets.
package result

import (
	"time"

	"nmb/internal/clock"
)

// Outcome is what became of one due request.
type Outcome uint8

const (
	// NotMeasured: the request is no sample (no socket, a local send failure, a full minute
	// buffer, a socket that ended while it was in flight): it says nothing about the line.
	NotMeasured Outcome = iota
	// Answered: its own reply came before the timeout.
	Answered
	// LostTimeout: it left the box and no reply came in time.
	LostTimeout
	// LostUnsendable: the network refused the send (no route, link down); lost like a timeout
	// (KF-0025).
	LostUnsendable
)

// Lost reports whether o is a lost sample.
func (o Outcome) Lost() bool { return o == LostTimeout || o == LostUnsendable }

// Result is one request's outcome. The times are the request's send (or due) time, never the
// time the outcome became known (KF-0361).
type Result struct {
	Target   int // the index of the target in the engine's configuration
	Outcome  Outcome
	TxMono   clock.Mono
	TxWallMs int64
	// RTT is the round trip of an Answered request as the minute books it (timing.Select);
	// zero for every other outcome (a value that was not measured is absent).
	RTT time.Duration
}
