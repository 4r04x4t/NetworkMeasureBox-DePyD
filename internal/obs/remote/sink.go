package remote

import (
	"bytes"
	"crypto/x509"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
)

// States of details.remote.state (brief 3.5.5; plain_unconfirmed is this part's addition for
// owner question Q2's provisional answer).
const (
	StateOff              = "off"
	StateConnecting       = "connecting"
	StateUp               = "up"
	StateTargetInvalid    = "target_invalid"
	StateTLSVerifyFailed  = "tls_verify_failed"
	StatePlainUnconfirmed = "plain_unconfirmed"
)

// Confirm is what confirms an audit record (brief 3.5.7, B19 (b)).
type Confirm int

const (
	// ConfirmWritten is the contract's confirmation (F-04c 3.8.3 point 1): the whole frame was
	// handed to the kernel, for TLS to the TLS layer, which wrote its record to the socket. It is
	// the one in force until B19 (b) is answered.
	ConfirmWritten Confirm = iota
	// ConfirmAcked: the peer's TCP acknowledged every byte of the frame (SIOCOUTQ against the
	// record's end offset), per record, without waiting for a drained socket.
	ConfirmAcked
)

// Backoff of the reconnect, on the Clock: 1 s doubling to 60 s.
const (
	backoffMin = time.Second
	backoffMax = 60 * time.Second
	ackPoll    = 50 * time.Millisecond
)

// Options are the sink's configuration, built by P-10's wiring from [logging] remote_target and
// remote_level and the platform's host name.
type Options struct {
	Clock    clock.Clock
	Target   Target
	Level    obslog.Level // remote_level
	Hostname string       // F-04d 4.8.5 Identity, or "" for the NILVALUE
	PID      int          // the process's pid (PROCID of audit records)
	Dialer   Dialer
	RootCAs  *x509.CertPool // nil: the system trust store
	Confirm  Confirm
	// PlainConfirmed is owner question Q2's provisional answer: plain syslog (UDP, TCP) only to a
	// target the owner confirmed as on the box's own network or reached through the box's VPN,
	// never decided from the address. nil: no plain target is confirmed.
	PlainConfirmed func(Target) bool
	// Collector is the link of the collector target (S-12d); a collector target without a
	// valid link is target_invalid.
	Collector *CollectorLink
	// Failed is the log core's hook for sink_failed (called without any lock held).
	Failed func(code string)
	// outq reads the unacknowledged bytes (tests replace it).
	outq func(*conn) (int64, error)
	// writeTimeout bounds one write (0: WriteTimeout); tests that drive the fake clock fast set
	// it high, so a write in progress is not cut by their steps.
	writeTimeout time.Duration
}

// Sink is the process's one remote sink: its components share it and its one connection.
type Sink struct {
	o     Options
	mu    sync.Mutex
	logQ  logQueue
	audit auditQueue
	state string
	conn  *conn
	// blocked is set once by New: a target this sink cannot use, or a plain one not confirmed.
	blocked bool

	logLast     int64 // the log path's last_delivered_ts
	logSeq      int64 // the collector target's counter of log lines sent (first_seq)
	logDropSent int64 // the drop count the collector was told
	hasLog      bool
	delivered   delivery
	written     int64 // last_written_seq
	hasWrit     bool
	confirmed   chan struct{} // closed and replaced at each confirmation

	wake chan struct{}
	quit chan struct{}
	done chan struct{}
	stop atomic.Bool
}

// New starts a sink. A target this sink cannot use, or a plain one that is not confirmed, gives
// a sink that sends nothing and says why in its state.
func New(o Options) *Sink {
	if o.outq == nil {
		o.outq = outq
	}
	if o.writeTimeout <= 0 {
		o.writeTimeout = WriteTimeout
	}
	s := &Sink{o: o, state: StateConnecting, confirmed: make(chan struct{}), wake: make(chan struct{}, 1),
		quit: make(chan struct{}), done: make(chan struct{})}
	switch {
	case o.Target.Kind == KindOff:
		s.state = StateOff
	case o.Target.Kind == KindCollector && !o.Collector.valid():
		s.state = StateTargetInvalid
	case o.Target.Plain() && (o.PlainConfirmed == nil || !o.PlainConfirmed(o.Target)):
		s.state = StatePlainUnconfirmed
	}
	switch {
	case s.state == StateConnecting && o.Target.Kind == KindCollector:
		go s.runCollector()
	case s.state == StateConnecting:
		go s.run()
	default:
		s.blocked = true
		close(s.done)
	}
	return s
}

// State is the sink's state (details.remote.state).
func (s *Sink) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// MinLevel is remote_level.
func (s *Sink) MinLevel() obslog.Level { return s.o.Level }

// Offer queues a log line; it never waits for the network.
func (s *Sink) Offer(l obslog.RemoteLine) {
	var frame []byte
	switch s.o.Target.Kind {
	case KindCollector:
		frame = bytes.TrimSuffix(l.Line, []byte("\n"))
	case KindUDP:
		d, err := Datagram(l, s.o.Hostname)
		if err != nil {
			s.mu.Lock()
			s.logQ.dropped++
			s.mu.Unlock()
			return
		}
		frame = d
	default:
		frame = OctetFrame(LogMessage(l, s.o.Hostname))
	}
	s.mu.Lock()
	if s.takesLogs() {
		s.logQ.push(logItem{frame: frame, level: l.Level})
	} else {
		s.logQ.dropped++
	}
	s.mu.Unlock()
	s.poke()
}

// takesLogs: the state in which log lines are queued (an audit stream the collector refused does
// not stop the log lines). The caller holds s.mu.
func (s *Sink) takesLogs() bool {
	switch s.state {
	case StateConnecting, StateUp, StateRemoteLost:
		return true
	}
	return false
}

func (s *Sink) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Close stops the writer; queued log lines are dropped, queued audit records stay unconfirmed.
func (s *Sink) Close() {
	if s.stop.CompareAndSwap(false, true) {
		close(s.quit)
	}
	<-s.done
}

// failed reports a failure to the log core, without a lock held.
func (s *Sink) failed(err error) {
	if s.o.Failed == nil {
		return
	}
	code := "io"
	switch {
	case errors.Is(err, errTLSVerify):
		code = StateTLSVerifyFailed
	case errors.Is(err, syscall.ECONNREFUSED):
		code = "refused"
	case errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.ECONNRESET):
		code = "closed"
	}
	s.o.Failed(code)
}
