// Package outage is the outage and loss-pattern engine (package M-02a, brief
// docs/briefs/M-02a.md; M-02's brief sections 3.1-3.6): a pure state machine fed with the
// probe's per-request outcomes (internal/probe/result). It reads no clock and no file; the
// times it works with are the results' own send times.
//
// The line is down when every deciding target (the public ones; the others only when there is
// no public one) has a run of consecutive lost results of at least MinProbes probes that
// reaches from the outage's start for at least Config.Threshold on the monotonic clock. A
// request the network refused to send is lost like one that timed out (KF-0025); one that was
// not measured is neither and ends the run. The outage starts at the latest first loss of
// those runs and ends at the send time of the first answered request of a deciding target; an
// answer of the local gateway never ends or hides one (KF-0026). Durations are on the
// monotonic clock (KF-0052).
//
// The results come in the order their outcomes are known, not in send order: a timeout is
// known Timeout after its send, an answer or a refused send at once, and which of two outcomes
// of one instant comes first is the engine's loop's affair. Nothing here depends on that
// order (package M-02a-fix3): every result waits until all requests sent before it have their
// outcome too, and is then applied, oldest send first (order.go). The decision (decide.go),
// the loss episodes and a row's lost probes are all read from that one sequence, so the same
// requests with the same outcomes give the same outages and the same counts, whenever the
// outcomes became known. The price is that a decision is up to one echo timeout late.
package outage

import (
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Limits and fixed rules (M-02 brief 3.2, 3.4, 3.6, 3.7).
const (
	// MinProbes is the least number of lost probes of a deciding target's run (M02-R1).
	MinProbes = 3
	// MacroSpan: a loss episode whose proven span is at least this is macro, else micro.
	MacroSpan = 5 * time.Second
	// ResumeMax is the longest stop of the probe after which an open outage is carried on.
	ResumeMax = 120 * time.Second
	// MaxTargets bounds Config.Roles (the probe's own bound).
	MaxTargets = 16
	// stepTolerance: the wall and the monotonic length of an outage may differ by this much
	// before the row says the wall clock stepped.
	stepTolerance = 2 * time.Second
	// lineGrace is added to the gap bound before the line state is unknown (a timeout is known
	// only the echo timeout after its send).
	lineGrace = 2 * time.Second
)

// Role is what a target is to the decision.
type Role uint8

const (
	// Public targets decide.
	Public Role = iota
	// Gateway is the local router: it never decides while a public target exists.
	Gateway
)

// Codes of a row and of the line state; never translated, never a conclusion.
const (
	CauseAllLost        = "all_targets_lost"
	CauseGatewayAnswers = "internet_lost_gateway_answers"
	// CausePortal: the uplink was behind a captive portal when the outage began (GAPS-6 item 6):
	// the portal, not the line, held the traffic; reports never count it as the line's outage.
	CausePortal = "captive_portal"
	SrcMono     = "mono"
	SrcBoot     = "boottime"
	SrcWall     = "wall_uncertain"
	// EndProbeStopped: the row ends at its last proven loss because the probe stopped; what
	// the line did after it is not known.
	EndProbeStopped = "probe_stopped"
	ClockUnsynced   = "unsynced"
	LineUp          = "up"
	LineLosing      = "losing" // every deciding target is inside a run of losses, below the threshold
	LineDown        = "down"
	LineUnknown     = "unknown"
)

// Config is what the detector decides with.
type Config struct {
	Roles     []Role
	Threshold time.Duration
	// MaxGap: two requests of one target sent further apart are a hole: the target's run ends
	// there, and an open outage with it.
	MaxGap time.Duration
	// RefMono and RefBoot are one reading of the monotonic clock and of the boot stamp, taken
	// together; BootOK false: the boot is not known, and no outage survives a restart.
	RefMono clock.Mono
	RefBoot clock.BootStamp
	BootOK  bool
	// InFlight gives the send time of a target's oldest request that has no outcome yet (the
	// zero Mono: none), as of the result being fed (engine.OldestInFlight). nil: nothing is
	// ever in flight (results in send order).
	InFlight func(target int) clock.Mono
	// Window is the most outcomes of one target that can be known while an older request of a
	// target is still in flight (echo timeout / interval, and some); 0: DefaultWindow. Past it
	// the oldest outcome is applied without waiting (order.go).
	Window int
	// Portal says whether the uplink is behind a captive portal now; nil: never.
	Portal func() bool
}

// Kind is what an event tells.
type Kind uint8

const (
	Opened Kind = iota + 1
	Closed
	Resumed
)

// Event is a transition and the outage's row as it then stands.
type Event struct {
	Kind Kind
	Row  Row
}

// Counts are the detector's counters since it was made.
type Counts struct {
	Outages                  uint64
	LineMicro, LineMacro     uint64 // an outage is a line macro episode
	TargetMicro, TargetMacro uint64
	Gaps                     uint64
	// Unordered: results that could not be applied in send order: the window was full (the
	// oldest waiting result was applied early), or the result was sent before one already
	// applied. 0 with an engine that says what is in flight and a window that fits it.
	Unordered uint64
}

// maxEvents bounds the transitions that wait for More; no more results are applied while it
// is reached.
const maxEvents = 4

type target struct {
	role     Role
	deciding bool
	q        ordered // the target in send order (order.go)
}

// Detector is the state machine. It is not safe for concurrent use.
type Detector struct {
	cfg Config
	t   []target
	// The open outage: its row so far, its start on the monotonic clock (not after a restart)
	// and on the boot clock, and its last loss.
	open               bool
	cur                Row
	startMono          clock.Mono
	startBoot          int64
	lastMono           clock.Mono
	lastWall, lastBoot int64
	// resumed: carried over a restart; pending: not yet confirmed by a loss of every deciding
	// target.
	resumed, pending bool
	// answered: an answer of a deciding target has been fed that ends the open outage once it
	// is applied (the line state is up already).
	answered bool
	seen     clock.Mono // the latest send time of a deciding sample that was fed
	counts   Counts
	// The results in send order and what is read from them (order.go, decide.go, line.go).
	g      group
	line   lineEpisode
	shadow shadow
	window int
	// The line episodes that have ended and wait to be known as an outage's or not (line.go).
	waiting  [maxWaiting]waiting
	nWaiting int
	// The transitions made and not yet handed over.
	events  [maxEvents]Event
	nEvents int
}

// New makes a detector; nil for a configuration it cannot decide with.
func New(cfg Config) *Detector {
	if len(cfg.Roles) == 0 || len(cfg.Roles) > MaxTargets || cfg.Threshold <= 0 || cfg.MaxGap <= 0 ||
		cfg.Window < 0 || cfg.Window > MaxWindow {
		return nil
	}
	d := &Detector{cfg: cfg, t: make([]target, len(cfg.Roles))}
	public := false
	for _, r := range cfg.Roles {
		public = public || r == Public
	}
	for i, r := range cfg.Roles {
		d.t[i].role, d.t[i].deciding = r, r == Public || !public
	}
	d.makeOrder()
	return d
}

// Feed takes one result and reports the first transition it made, if any; More gives the
// others (applying one result can end an outage, and the results that waited behind it can
// open the next). A result changes something only when it is applied, which is when no
// request sent before it is in flight any more.
func (d *Detector) Feed(r result.Result) (Event, bool) {
	if r.Target < 0 || r.Target >= len(d.t) || r.TxMono.IsZero() {
		return Event{}, false
	}
	if d.t[r.Target].deciding {
		d.fed(r)
	}
	d.order(r)
	return d.More()
}

// fed notes a deciding result for the line state, which is told from what is known, not only
// from what is applied: the latest sample, and an answer that will end the open outage.
func (d *Detector) fed(r result.Result) {
	if r.Outcome != result.NotMeasured && (d.seen.IsZero() || r.TxMono.After(d.seen)) {
		d.seen = r.TxMono
	}
	if d.open && r.Outcome == result.Answered && (d.resumed || !r.TxMono.Before(d.startMono)) {
		d.answered = true
	}
}

// More hands over the next transition that waits, and applies what could not be applied while
// the transitions were full.
func (d *Detector) More() (Event, bool) {
	if d.nEvents == 0 {
		return Event{}, false
	}
	ev := d.events[0]
	if d.nEvents = copy(d.events[:], d.events[1:d.nEvents]); d.nEvents == 0 {
		d.release() // what was held back while the transitions were full
	}
	return ev, true
}

func (d *Detector) emit(kind Kind, row Row) {
	d.events[d.nEvents] = Event{Kind: kind, Row: row} // (apply is not called while the events are full)
	d.nEvents++
}

// Flush applies what still waits for a request in flight (the probe stops: nothing will come)
// and counts the line episodes that waited for an outage; it returns a transition this made.
// It is called again while it returns one.
func (d *Detector) Flush() (Event, bool) {
	if d.applyFirst(&d.g, len(d.g.wait)); len(d.g.wait) == 0 {
		d.flushLine()
	}
	return d.More()
}

func (d *Detector) inFlight(target int) clock.Mono {
	if d.cfg.InFlight == nil {
		return clock.Mono{}
	}
	return d.cfg.InFlight(target)
}

// bootMs is m on the boot clock; 0 when the boot is not known.
func (d *Detector) bootMs(m clock.Mono) int64 {
	if !d.cfg.BootOK {
		return 0
	}
	return d.cfg.RefBoot.Ms + m.Sub(d.cfg.RefMono).Milliseconds()
}

// Open is the open outage's row so far.
func (d *Detector) Open() (Row, bool) { return d.cur, d.open }

// Counts are the counters.
func (d *Detector) Counts() Counts { return d.counts }

// Window is the window of each target (Config.Window, or DefaultWindow).
func (d *Detector) Window() int { return d.window }

// LineState is the line as the detector knows it at now: unknown while no deciding sample is
// recent (also before the first one); down while an outage is open and no answer that ends it
// is known.
func (d *Detector) LineState(now clock.Mono) string {
	switch {
	case d.seen.IsZero() || now.Sub(d.seen) > d.cfg.MaxGap+lineGrace:
		return LineUnknown
	case d.open && !d.answered:
		return LineDown
	case d.line.active && !d.open:
		return LineLosing
	}
	return LineUp
}
