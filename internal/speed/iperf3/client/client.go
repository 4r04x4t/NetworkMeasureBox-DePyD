// Package client runs one iPerf3 test against a server (brief M-09 3.1, 3.2): one control
// connection with the cookie, the parameter exchange, TCP data streams in one direction, the
// client's own timer, the results exchange and the end. Every wait has a deadline on the
// injected clock and every connection is closed when the run's context ends, so a cancel or a
// stuck server never holds the run (KF-0052: monotonic time only).
//
// Memory is bounded by the Config: one buffer per stream (BlockSize for a sender, RecvBuffer for
// a receiver), the server's results at most MaxResults bytes. Nothing is allocated per read or
// write (REQ-PP-0084).
package client

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/proto"
)

// Phases of a failure, recorded in the engine's record (brief M-09 3.1 point 10).
const (
	PhaseConnect     = "connect"
	PhaseCookie      = "cookie"
	PhaseAfterParams = "after_params"
	PhaseStreams     = "streams"
	PhaseRunning     = "running"
	PhaseResults     = "results"
	PhaseEnd         = "end"
)

// Deadlines (brief M-09 3.2): the control connect 4 s as Python's --connect-timeout 4000, each
// wait for a state byte or a frame 10 s†, the whole run its time plus 15 s†.
const (
	ConnectTimeout = 4 * time.Second
	PhaseWait      = 10 * time.Second
	RunSlack       = 15 * time.Second
	sampleEvery    = time.Second
)

// Config is one test. Address is host:port as the dialer takes it.
type Config struct {
	Address    string
	Reverse    bool // true: the server sends (download); false: the client sends (upload)
	Streams    int
	Duration   time.Duration
	BlockSize  int // bytes per write of a sending stream, sent as "len"
	RecvBuffer int // bytes per read of a receiving stream
	// SockRecvBuffer is SO_RCVBUF asked on each receiving stream; 0 leaves the kernel to
	// autotune it (spec/vectors/speed/iperf3-recv-window.json).
	SockRecvBuffer int
	MaxResults     int    // the largest result frame read from the server
	MaxBytes       uint64 // stop when the payload of both directions reaches it; 0 = no limit
	ClientVersion  string // the own identity in "client_version"
}

// Limits of a Config this package accepts.
const (
	maxStreams  = 128
	minBuffer   = 1 << 10
	maxBuffer   = 1 << 20
	maxDuration = time.Hour
)

func (c Config) validate() error {
	switch {
	case c.Address == "":
		return errors.New("iperf3 client: no address")
	case c.Streams < 1 || c.Streams > maxStreams:
		return fmt.Errorf("iperf3 client: %d streams", c.Streams)
	case c.Duration < time.Second || c.Duration > maxDuration || c.Duration%time.Second != 0:
		return fmt.Errorf("iperf3 client: duration %v (whole seconds, 1 s to 1 h)", c.Duration)
	case c.BlockSize < minBuffer || c.BlockSize > maxBuffer, c.RecvBuffer < minBuffer || c.RecvBuffer > maxBuffer:
		return fmt.Errorf("iperf3 client: buffers %d/%d out of %d..%d", c.BlockSize, c.RecvBuffer, minBuffer, maxBuffer)
	case c.SockRecvBuffer != 0 && (c.SockRecvBuffer < minSockRecvBuffer || c.SockRecvBuffer > maxSockRecvBuffer):
		return fmt.Errorf("iperf3 client: socket receive buffer %d out of %d..%d", c.SockRecvBuffer, minSockRecvBuffer, maxSockRecvBuffer)
	case c.MaxResults < 1<<10 || c.MaxResults > 1<<20:
		return fmt.Errorf("iperf3 client: results limit %d", c.MaxResults)
	}
	return nil
}

// Deps are what a run uses from outside.
type Deps struct {
	Dial   speed.DialFunc
	Clock  clock.Clock
	Random func([]byte) error // random bytes for the cookie and the payload seed (kernrand.Read)
	// TCPInfo reads a connection's TCP_INFO; nil reads it with getsockopt.
	TCPInfo func(conn any) (TCPInfo, bool)
	// SockBuf sets and reads SO_RCVBUF; nil uses setsockopt/getsockopt.
	SockBuf SockBufFunc
	// Meter, when set, gets this test's payload written and read so far after every write and
	// read: two atomic stores, never a call out of the stream goroutines.
	Meter *speed.Meter
}

// TCPInfo is the part of the kernel's struct tcp_info the client uses.
type TCPInfo struct {
	RTT          time.Duration // smoothed RTT
	RcvRTT       time.Duration // the receiver's RTT estimate (tcpi_rcv_rtt), 0 when none
	MinRTT       time.Duration // the smallest RTT seen (tcpi_min_rtt), 0 when the kernel had none
	SndCwnd      uint32        // segments
	SndMSS       uint32        // bytes
	TotalRetrans uint32
}

// Measurement is what one test measured. Counts are payload bytes.
type Measurement struct {
	Reverse    bool
	Streams    int
	Remote     netip.AddrPort // the address the control connection reached
	Local      netip.AddrPort
	Window     time.Duration // from TEST_RUNNING to the client's TEST_END
	Sent       uint64        // all bytes this side sent
	Received   uint64        // all bytes this side received
	WindowRecv uint64        // bytes received inside Window (download rate)
	PerStream  []uint64      // bytes per stream (sent or received)
	Server     proto.Results
	Local1s    Samples    // sending streams' TCP_INFO (upload only)
	Recv       RecvWindow // receiving streams' buffers and RTT (download only)
	Congestion string     // this side's congestion algorithm, "" when not read
	// BudgetAfterWindow: the byte budget was crossed by bytes after the window (the measurement
	// is kept).
	BudgetAfterWindow bool
}

// Samples are the 1-s TCP_INFO readings of the sending streams.
type Samples struct {
	Known       bool
	RTTSum      time.Duration
	RTTCount    int
	MaxCwndB    uint64
	Retransmits uint64
}

// Failure is a run that did not measure: the reason code, the phase and, for a SERVER_ERROR,
// the server's report.
type Failure struct {
	Reason speed.Reason
	Phase  string
	Server *proto.ServerErrorReport
	Err    error
}

func (f *Failure) Error() string {
	msg := fmt.Sprintf("iperf3 %s in phase %s", f.Reason, f.Phase)
	if f.Server != nil {
		msg += fmt.Sprintf(" (server error %d)", f.Server.Number)
	}
	if f.Err != nil {
		msg += ": " + f.Err.Error()
	}
	return msg
}

func (f *Failure) Unwrap() error { return f.Err }

// errBudget is the cause of a run stopped by its byte budget.
var errBudget = errors.New("iperf3: data budget reached")

// Run runs one test. A test that did not measure returns a *Failure; the Measurement then still
// holds the bytes moved.
func Run(ctx context.Context, cfg Config, deps Deps) (Measurement, error) {
	if err := cfg.validate(); err != nil {
		return Measurement{}, &Failure{Reason: speed.ReasonPlanRefused, Phase: PhaseConnect, Err: err}
	}
	if deps.Dial == nil || deps.Clock == nil || deps.Random == nil {
		return Measurement{}, &Failure{Reason: speed.ReasonPlanRefused, Phase: PhaseConnect, Err: errors.New("iperf3 client: missing dependency")}
	}
	cookie, err := proto.NewCookie(deps.Random)
	if err != nil {
		return Measurement{}, &Failure{Reason: speed.ReasonPlanRefused, Phase: PhaseConnect, Err: err}
	}
	s := newSession(cfg, deps, cookie)
	return s.run(ctx)
}
