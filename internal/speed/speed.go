// Package speed holds the minimal types a speed engine and the runner share (package M-09a,
// brief M-09 section 6). The runner (M-04) has no contract yet; these types are the shape the
// iPerf3 engine implements and are written for M-04 to adopt or replace: an Engine runs one
// Request and returns one Result whose values are each optional (nil = NULL, never 0), with
// the per-direction outcomes and a refusal the runner turns into the row's status and the
// refusal pause (brief M-09 3.5, 3.6). Nothing here schedules, stores or pauses.
package speed

import (
	"context"
	"net"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
)

// Engine is one speed engine (brief M-09 section 6).
type Engine interface {
	// Code is the engine's code in F-04b's engine list ("iperf3").
	Code() string
	// Run runs one request. Cancellation only through ctx; the error is for a request the
	// engine could not even consider (a missing dependency); every measured or failed run is a
	// Result with its Reason.
	Run(ctx context.Context, req Request) (Result, error)
}

// DialFunc opens a TCP connection bound to the measured link (F-04d 4.1.7: bind before
// connect). The connection must be a *net.TCPConn or another syscall.Conn so that TCP_INFO can
// be read; an engine that gets something else records the value as not measured.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Request is one run as the runner hands it to an engine.
type Request struct {
	Dial    DialFunc    // bound dialer of the measured link
	Clock   clock.Clock // every duration and deadline (Mono only)
	Budget  Budget      // M-05's decision for this run
	Trigger Trigger     // who started it (F-04b trigger code)
	Link    Link        // what is known of the measured link
	Target  Target      // the server
	Plan    Plan        // what to measure
	// Meter, when set, holds the payload of the current try so far, for the runner to poll
	// (a live figure). The engine only stores into it, never waits on it.
	Meter *Meter
}

// Meter is a live payload figure an engine stores and a runner polls: two atomic counters, no
// callback, so a slow reader can never hold a run (safe on 32-bit CPUs: atomic.Uint64).
type Meter struct {
	down atomic.Uint64
	up   atomic.Uint64
}

// Load returns the figure now.
func (m *Meter) Load() Usage { return Usage{BytesDown: m.down.Load(), BytesUp: m.up.Load()} }

// Store sets the figure.
func (m *Meter) Store(u Usage) {
	m.down.Store(u.BytesDown)
	m.up.Store(u.BytesUp)
}

// Trigger is who started a run (F-04b trigger codes; the subset an engine needs).
type Trigger string

// The triggers.
const (
	TriggerPerson    Trigger = "manual"
	TriggerScheduled Trigger = "scheduled"
	TriggerCollector Trigger = "collector"
)

// Budget is M-05's data decision for one run (brief M-09 3.8, Blocked B2): Decided false
// refuses the run before any connection (fail closed); Unlimited true means no byte stop;
// otherwise the engine stops when its own byte count reaches MaxBytes.
type Budget struct {
	Decided   bool
	Unlimited bool
	MaxBytes  uint64
}

// Link is what the runner knows of the measured link. A zero SpeedBps means "not reported".
type Link struct {
	Name     string // interface name, for the record only
	SpeedBps uint64 // negotiated speed in bit/s; 0 = not known
}

// Target is one server: host (name or address) and port, and the listed port range when the
// public list gives one (first port == Port).
type Target struct {
	Host      string
	Port      uint16
	RangeLast uint16 // 0 = no range
}

// Protocol is the transport of a run.
type Protocol string

// The protocols.
const (
	ProtocolTCP Protocol = "tcp"
	ProtocolUDP Protocol = "udp"
)

// Direction is what a run measures (brief M-09 3.2).
type Direction string

// The directions. Both is download, then upload, as one row.
const (
	DirectionDown  Direction = "down"
	DirectionUp    Direction = "up"
	DirectionBoth  Direction = "both"
	DirectionBidir Direction = "bidir"
)

// Plan is what to measure.
type Plan struct {
	Protocol  Protocol
	Streams   int
	Duration  time.Duration
	Omit      time.Duration
	Direction Direction
	UDPRate   uint64 // total bit/s per direction; UDP only
}

// Result is one run's outcome: the speedtest columns an engine fills (F-04b 3.5.5), each nil
// when not measured, the reason when not every asked direction was measured, the
// per-direction outcomes, a refusal, the bytes moved and the CPU record.
type Result struct {
	Reason     Reason // "" when every asked direction was measured
	Down       *Outcome
	Up         *Outcome
	Refused    *Refused
	DownBps    *float64
	UpBps      *float64
	Retrans    *int64
	UpLoadedMs *float64 // loaded latency of the upload (TCP smoothed RTT under load)
	TCPWindow  *string
	Streams    *int
	IPVersion  *int
	ServerIP   string
	ServerPort uint16
	// ServerName and ServerLocation name the server when the engine knows them and the runner
	// has no record parser for it (an engine whose result has no record format).
	ServerName     string
	ServerLocation string
	Usage          Usage
	CPU            CPU
	RawJSON        []byte
	// NoRow: the engine did not start because a gate only a person can open is closed (RTR's
	// terms not accepted, brief M-08 4.8): no traffic, and the runner stores no row.
	NoRow bool
}

// Outcome is one asked direction's result: measured or the reason it was not, and the phase of
// the protocol where it failed.
type Outcome struct {
	Measured bool
	Reason   Reason
	Phase    string
}

// Refused is a refusal by the service, for the runner's refusal pause (brief M-09 3.6, B1).
// RetryAfter zero means "none given": the standard doubling pause.
type Refused struct {
	Service    string // "iperf3:<host>:<port>"
	RetryAfter time.Duration
	Probable   bool  // a failure right after the parameters, not a stated refusal
	Code       int32 // the service's own error number, 0 when none
	Phase      string
}

// Usage is the payload bytes the engine moved in each direction, counted in every run, failed
// or not (M-05 counts them against the cap).
type Usage struct {
	BytesDown uint64
	BytesUp   uint64
}

// CPU is the process CPU time spent during the run (REQ-RM-0025). Known false: not read.
// Limited: the process used nearly all the CPU it could get, so the rate may be the box's
// limit, not the line's.
type CPU struct {
	Known   bool
	Time    time.Duration
	Elapsed time.Duration
	CPUs    int
	Limited bool
}
