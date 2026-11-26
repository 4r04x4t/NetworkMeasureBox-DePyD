package engine

import (
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/sock"
)

// Stats is the engine's reading for the status record and the log (brief 3.9): counters, the
// sockets, and per target its counters, last round trip and last finished minute. The engine
// writes it; any goroutine reads it with Snapshot. 64-bit counters are atomic.Uint64 values,
// which are aligned on 32-bit platforms by their type.
type Stats struct {
	duplicate, late, foreign, ticksSkipped, overCapacity, pendingOverwritten atomic.Uint64
	rttKernel, rttMono                                                       atomic.Uint64
	sent, answered, lostTimeout, lostUnsendable, notMeasured                 []atomic.Uint64

	mu      sync.Mutex
	targets []TargetReading
	sockets [2]SocketReading
	sendErr string
	minutes uint64
}

// TargetReading is one target in a snapshot.
type TargetReading struct {
	Addr                                                     netip.Addr
	Sent, Answered, LostTimeout, LostUnsendable, NotMeasured uint64
	LastRTTUs                                                uint32 // the last answered round trip; 0: none yet
	// Last is the target's latest finished minute, also one without samples (Sent 0), which is
	// never emitted: the status then shows its gaps only.
	Last    minute.Summary
	HasLast bool
}

// SocketReading is one family's socket in a snapshot.
type SocketReading struct {
	Needed bool
	Open   bool
	Reason string // why it is not open (a code)
	Stamps sock.Stamps
	RcvBuf int
}

// Snapshot is a consistent copy of the reading.
type Snapshot struct {
	Targets                                                                  []TargetReading
	Sockets                                                                  [2]SocketReading // IPv4, IPv6
	Duplicate, Late, Foreign, TicksSkipped, OverCapacity, PendingOverwritten uint64
	RTTKernel, RTTMono, Minutes                                              uint64
	SendError                                                                string
}

func newStats(n int) *Stats {
	return &Stats{sent: make([]atomic.Uint64, n), answered: make([]atomic.Uint64, n), lostTimeout: make([]atomic.Uint64, n),
		lostUnsendable: make([]atomic.Uint64, n), notMeasured: make([]atomic.Uint64, n), targets: make([]TargetReading, n)}
}

func (s *Stats) add(c *atomic.Uint64, n uint64) { c.Add(n) }

// addTarget adds one to the target's counter of the family given (one of the slices).
func (s *Stats) addTarget(i int, c *[]atomic.Uint64) { (*c)[i].Add(1) }

// subTarget takes one off (a request that turned out not measured is no longer sent).
func (s *Stats) subTarget(i int, c *[]atomic.Uint64) { (*c)[i].Add(^uint64(0)) }

func (s *Stats) setTarget(i int, a netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets[i].Addr = a
}

func (s *Stats) setSocket(f echo.Family, open bool, reason string, st sock.Stamps, rcvbuf int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := 0
	if f == echo.V6 {
		i = 1
	}
	s.sockets[i] = SocketReading{Needed: true, Open: open, Reason: reason, Stamps: st, RcvBuf: rcvbuf}
}

func (s *Stats) lastRTT(i int, rtt time.Duration) {
	us := uint32(min(max(rtt/time.Microsecond, 1), 1<<32-1)) // #nosec G115 -- clamped to the uint32 range
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets[i].LastRTTUs = us
}

func (s *Stats) minuteDone(m minute.Summary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets[m.Target].Last, s.targets[m.Target].HasLast = m, true
	if m.Sent > 0 {
		s.minutes++ // the minutes emitted: one per target and minute (target-minutes)
	}
}

// sendError keeps the errno code of the last send that failed (status).
func (s *Stats) sendError(err error) {
	code := "other"
	if errno, ok := err.(syscall.Errno); ok { // the socket's Send returns the errno itself: no allocation
		code = errnoCode(errno)
	} else if errno, ok := wrappedErrno(err); ok {
		code = errnoCode(errno)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendErr = code
}

// wrappedErrno finds an errno inside a wrapped error.
func wrappedErrno(err error) (syscall.Errno, bool) {
	var errno syscall.Errno
	ok := errors.As(err, &errno)
	return errno, ok
}

func errnoCode(e syscall.Errno) string {
	// an array, not a map: it stays on the stack, and a router whose every send fails (no
	// route: 8 sends a second) allocates nothing here
	codes := [...]struct {
		e syscall.Errno
		c string
	}{{syscall.EPERM, "eperm"}, {syscall.EACCES, "eacces"}, {syscall.EINVAL, "einval"}, {syscall.EMSGSIZE, "emsgsize"},
		{syscall.ENOBUFS, "enobufs"}, {syscall.EAGAIN, "eagain"}, {syscall.ENOMEM, "enomem"}, {syscall.ENETUNREACH, "enetunreach"},
		{syscall.EHOSTUNREACH, "ehostunreach"}, {syscall.ENETDOWN, "enetdown"}, {syscall.EHOSTDOWN, "ehostdown"},
		{syscall.ENODEV, "enodev"}, {syscall.EADDRNOTAVAIL, "eaddrnotavail"}}
	for _, c := range codes {
		if c.e == e {
			return c.c
		}
	}
	return "other"
}

// Snapshot copies the reading.
func (s *Stats) Snapshot() Snapshot {
	s.mu.Lock()
	out := Snapshot{Targets: append([]TargetReading(nil), s.targets...), Sockets: s.sockets, SendError: s.sendErr, Minutes: s.minutes}
	s.mu.Unlock()
	for i := range out.Targets {
		t := &out.Targets[i]
		t.Sent, t.Answered, t.LostTimeout = s.sent[i].Load(), s.answered[i].Load(), s.lostTimeout[i].Load()
		t.LostUnsendable, t.NotMeasured = s.lostUnsendable[i].Load(), s.notMeasured[i].Load()
	}
	out.Duplicate, out.Late, out.Foreign = s.duplicate.Load(), s.late.Load(), s.foreign.Load()
	out.TicksSkipped, out.OverCapacity, out.PendingOverwritten = s.ticksSkipped.Load(), s.overCapacity.Load(), s.pendingOverwritten.Load()
	out.RTTKernel, out.RTTMono = s.rttKernel.Load(), s.rttMono.Load()
	return out
}
