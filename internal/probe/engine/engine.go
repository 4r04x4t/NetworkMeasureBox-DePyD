// Package engine is the probe's send and receive loop (package M-01, brief docs/briefs/M-01.md
// 3.4-3.6, 6.2): fixed-rate ticks on the monotonic clock, one echo request per target per tick,
// the pending table, the outcome of every due request (answered, lost by timeout, lost because
// it could not be sent, or not measured), and the minute summaries of each target.
//
// One goroutine (Run) owns all state; the sockets' readers hand their datagrams over channels.
// Durations are on the Clock's Mono only (KF-0052); the wall clock gives the stored send time
// and the minute a sample belongs to (KF-0361: a sample is stamped with its send time, never
// its receive or expiry time). A tick that comes more than one interval late is skipped, never
// sent in a burst (counted, no sample). A failure of the probe itself (no socket, a refused
// option, a local send error) gives no sample at all: the line is not blamed for the probe's
// fault (REQ-TS-0075). A due request that cannot leave because the network says so (no route,
// link down) is lost at once (REQ-RM-1144, KF-0025).
//
// A minute is finished at its end plus the echo timeout plus FinishOffset (brief 3.6.1): then
// every request of it is answered or lost, and its summary goes to Deps.Emit. A minute that
// was still open when the engine stops is not emitted (it would show a short count).
package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/result"
	"nmb/internal/probe/sock"
)

// Limits of brief 3.8 (spec/probe/limits.json).
const (
	MinInterval = 10 * time.Millisecond
	MaxInterval = 60 * time.Second
	// Timeout is the echo timeout, fixed (Python engine.py@ad3758c:106).
	Timeout = 1500 * time.Millisecond
	// FinishOffset is the margin after the timeout before a minute is finished (brief 3.6.1 †).
	FinishOffset = 100 * time.Millisecond
	// MaxTargets bounds the target list ([probe] targets, F-04a 3.5.6).
	MaxTargets = 16
	// ReopenEvery is the time between two tries to open a socket that failed.
	ReopenEvery = 60 * time.Second
	minuteMs    = 60_000
	// staleMinute: an accumulator older than this on the monotonic clock is finished even
	// when the wall clock went back and says its minute is not over.
	staleMinute = 2 * time.Minute
)

// Conn is an open echo socket (sock.Socket, or a fake in the tests).
type Conn interface {
	Send(b []byte, dst netip.Addr) error
	Packets() <-chan sock.Packet
	Stamps() sock.Stamps
	RcvBuf() int
	Dropped() uint64
	ReadErrors() uint64
	Close() error
}

// Config is what the engine measures.
type Config struct {
	Targets  []netip.Addr
	Interval time.Duration
	// AllowLoopback lets a loopback address be a target. Only the seccomp trace helper
	// (tools/router/daemonprobe) sets it, to have replies without a network; no profile does
	// (a loopback target always answers and would hide every outage).
	AllowLoopback bool
}

// Deps is everything the engine uses.
type Deps struct {
	Clock clock.Clock
	// Open makes the socket of a family.
	Open func(echo.Family) (Conn, error)
	// Random fills the nonce (internal/statefile/kernrand.Read on the router: never crypto/rand).
	Random func([]byte) error
	// Emit takes each finished minute of a target; it must not block.
	Emit func(minute.Summary)
	// Result, when set, takes the outcome of every due request at the moment it is known
	// (package M-02a: the outage engine's input); it must not block.
	Result func(result.Result)
}

// Errors of New.
var (
	ErrConfig = errors.New("engine: invalid configuration")
	ErrDeps   = errors.New("engine: missing dependency")
)

// target is one probed address and its minutes.
type target struct {
	addr netip.Addr
	fam  echo.Family
	acc  [2]minute.Acc
	// first is the Mono of each accumulator's first request; inflight its requests still pending.
	first    [2]clock.Mono
	inflight [2]int
	j3550    minute.Jitter3550
}

// family is one socket and its reader's channel.
type family struct {
	fam      echo.Family
	conn     Conn
	packets  <-chan sock.Packet
	gen      uint32
	needed   bool
	nextOpen clock.Mono
	reason   string // why there is no socket: "", ReasonNotPermitted, ReasonSocketFailed
}

// Engine is one probe run.
type Engine struct {
	clk      clock.Clock
	deps     Deps
	interval time.Duration
	targets  []target
	fams     [2]family
	nonce    uint64
	counter  uint32
	seq      uint16
	pend     pendingTable
	buf      [echo.MsgLen]byte
	scratch  []uint32
	t0       clock.Mono
	k        int64 // the next tick is t0 + k*interval
	stats    *Stats
	// stopping: the context ended; nothing is sent any more, the requests in flight are
	// resolved until stopAt, then the finished minutes are emitted and Run returns.
	stopping bool
	stopAt   clock.Mono
}

// New checks the configuration and makes the engine; Run starts it.
func New(cfg Config, d Deps) (*Engine, error) {
	if d.Clock == nil || d.Open == nil || d.Random == nil || d.Emit == nil {
		return nil, ErrDeps
	}
	if cfg.Interval < MinInterval || cfg.Interval > MaxInterval || len(cfg.Targets) == 0 || len(cfg.Targets) > MaxTargets {
		return nil, ErrConfig
	}
	e := &Engine{clk: d.Clock, deps: d, interval: cfg.Interval, stats: newStats(len(cfg.Targets))}
	e.fams[0].fam, e.fams[1].fam = echo.V4, echo.V6
	perMinute := int(time.Minute/cfg.Interval) + 2
	for i, a := range cfg.Targets {
		if err := checkTarget(a, cfg.AllowLoopback); err != nil {
			return nil, fmt.Errorf("%w: target %d: %w", ErrConfig, i, err)
		}
		t := target{addr: a.Unmap(), fam: echo.V6}
		if t.addr.Is4() {
			t.fam = echo.V4
		}
		t.acc[0], t.acc[1] = minute.NewAcc(perMinute), minute.NewAcc(perMinute)
		e.targets = append(e.targets, t)
		e.famOf(t.fam).needed = true
		e.stats.setTarget(i, t.addr)
	}
	e.scratch = make([]uint32, perMinute)
	e.pend = newPendingTable(len(cfg.Targets) * (int(Timeout/cfg.Interval) + 3))
	var nonce [8]byte
	if err := d.Random(nonce[:]); err != nil {
		return nil, fmt.Errorf("engine: nonce: %w", err)
	}
	for _, b := range nonce {
		e.nonce = e.nonce<<8 | uint64(b)
	}
	return e, nil
}

// errRefusedClass: an address the probe never pings (brief 3.3.1 †: a loopback target always
// answers and hides every outage).
var errRefusedClass = errors.New("refused address class")

func checkTarget(a netip.Addr, loopbackOK bool) error {
	a = a.Unmap()
	if a.IsLoopback() && loopbackOK {
		return nil
	}
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) || a.Zone() != "" {
		return errRefusedClass
	}
	return nil
}

// outcome hands one request's outcome to Deps.Result. The directive is for size only (the
// verifier of M-02a measured 536 B of xz on the router build): inlined into its ten call sites
// the code is ten times there; nothing depends on it for correctness.
//
//go:noinline
func (e *Engine) outcome(target int, o result.Outcome, tx clock.Mono, txWallNs int64) {
	if e.deps.Result != nil {
		e.deps.Result(result.Result{Target: target, Outcome: o, TxMono: tx, TxWallMs: txWallNs / int64(time.Millisecond)})
	}
}

// OldestInFlight is the send time of the target's oldest request that has no outcome yet (the
// zero Mono: none). Only for Deps.Result's own use, on the engine's goroutine: a reader that
// counts consecutive losses must not count past it, for that request may still be answered.
func (e *Engine) OldestInFlight(target int) clock.Mono {
	var oldest clock.Mono
	for i := range e.pend.slots {
		if s := &e.pend.slots[i]; s.state == slotPending && s.target == target && (oldest.IsZero() || s.txMono.Before(oldest)) {
			oldest = s.txMono
		}
	}
	return oldest
}

// InFlightAfter is the send time of the target's earliest request with no outcome yet that
// was sent after the given time (the zero Mono: none). As OldestInFlight, only for
// Deps.Result's own use on the engine's goroutine: with it a reader tells a hole in the sends
// from requests that are only not answered yet.
func (e *Engine) InFlightAfter(target int, after clock.Mono) clock.Mono {
	var next clock.Mono
	for i := range e.pend.slots {
		s := &e.pend.slots[i]
		if s.state == slotPending && s.target == target && s.txMono.After(after) && (next.IsZero() || s.txMono.Before(next)) {
			next = s.txMono
		}
	}
	return next
}

func (e *Engine) famOf(f echo.Family) *family {
	if f == echo.V6 {
		return &e.fams[1]
	}
	return &e.fams[0]
}

// Stats is the engine's reading for the status (safe from any goroutine).
func (e *Engine) Stats() *Stats { return e.stats }

// Run sends and receives until ctx ends. Then it sends nothing more, resolves the requests in
// flight (an answer or the timeout, at most Timeout: brief 3.6.1), emits every minute that is
// over by the wall clock (the minute still open is not: it would show a short count) and
// returns ctx's error.
func (e *Engine) Run(ctx context.Context) error {
	e.start()
	defer e.closeAll()
	timer := e.clk.NewTimer(e.untilWake())
	defer timer.Stop()
	done := ctx.Done()
	for {
		select {
		case <-done:
			done = nil
			e.beginStop()
		case p, ok := <-e.fams[0].packets:
			e.onPacket(&e.fams[0], p, ok)
		case p, ok := <-e.fams[1].packets:
			e.onPacket(&e.fams[1], p, ok)
		case <-timer.C():
			e.onTimer()
		}
		if e.stopped() {
			return ctx.Err()
		}
		timer.Reset(e.untilWake())
	}
}

// beginStop starts the stop: no tick any more, the requests in flight get Timeout at most.
func (e *Engine) beginStop() {
	e.stopping, e.stopAt = true, e.clk.Mono().Add(Timeout)
}

// stopped: while stopping, once nothing is in flight or stopAt passed, the rest is resolved
// (lost by timeout), the minutes that are over are emitted, and the engine is done.
func (e *Engine) stopped() bool {
	now := e.clk.Mono()
	if !e.stopping || e.pend.open > 0 && now.Before(e.stopAt) {
		return false
	}
	e.expire(e.stopAt.Add(Timeout)) // whatever is left counts as timed out
	e.finishOver()
	return true
}

// finishOver emits every accumulator whose minute is over by the wall clock, older first.
func (e *Engine) finishOver() {
	cur := e.clk.Wall().UnixMilli() / minuteMs
	for i := range e.targets {
		t := &e.targets[i]
		for _, ai := range t.olderFirst() {
			if t.acc[ai].Used && t.acc[ai].Minute < cur {
				e.finish(i, ai)
			}
		}
	}
}

// start opens the sockets and sets the first tick at once.
func (e *Engine) start() {
	e.t0, e.k = e.clk.Mono(), 0
	for i := range e.fams {
		e.open(&e.fams[i])
	}
}

func (e *Engine) closeAll() {
	for i := range e.fams {
		if f := &e.fams[i]; f.conn != nil {
			_ = f.conn.Close()
			f.conn, f.packets = nil, nil
		}
	}
}

// Socket failure reasons (status codes, brief 6.8).
const (
	ReasonNotPermitted = "icmp_not_permitted"
	ReasonSocketFailed = "socket_failed"
)

// open tries the socket of a needed family; a failure is tried again ReopenEvery later.
func (e *Engine) open(f *family) {
	if !f.needed || f.conn != nil {
		return
	}
	conn, err := e.deps.Open(f.fam)
	if err != nil {
		f.reason = ReasonSocketFailed
		if errors.Is(err, sock.ErrNotPermitted) {
			f.reason = ReasonNotPermitted
		}
		f.nextOpen = e.clk.Mono().Add(ReopenEvery)
		e.stats.setSocket(f.fam, false, f.reason, sock.StampsNone, 0)
		return
	}
	f.conn, f.packets, f.reason = conn, conn.Packets(), ""
	f.gen++
	e.stats.setSocket(f.fam, true, "", conn.Stamps(), conn.RcvBuf())
}

// untilWake is the time to the next thing the loop must do: a tick, an expiry, a finished
// minute, a socket to try again.
func (e *Engine) untilWake() time.Duration {
	now := e.clk.Mono()
	wake := e.nextTick().Sub(now)
	if e.stopping {
		wake = e.stopAt.Sub(now)
	}
	if d, ok := e.pend.untilExpiry(now); ok && d < wake {
		wake = d
	}
	if d, ok := e.untilFinish(); ok && d < wake {
		wake = d
	}
	for i := range e.fams {
		if f := &e.fams[i]; f.needed && f.conn == nil {
			wake = min(wake, f.nextOpen.Sub(now))
		}
	}
	return max(wake, 0)
}

func (e *Engine) nextTick() clock.Mono { return e.t0.Add(time.Duration(e.k) * e.interval) }

// onTimer does what is due: the expiries first (a request of a finished minute is never left
// pending), then the finished minutes, a due tick, and the socket retries.
func (e *Engine) onTimer() {
	now := e.clk.Mono()
	e.expire(now)
	e.finishMinutes(now)
	if !e.stopping && !now.Before(e.nextTick()) {
		e.tick(now)
	}
	for i := range e.fams {
		if f := &e.fams[i]; f.needed && f.conn == nil && !now.Before(f.nextOpen) {
			e.open(f)
		}
	}
}

// tick sends the round of a due tick, or skips the ticks that are more than one interval late.
func (e *Engine) tick(now clock.Mono) {
	late := now.Sub(e.nextTick())
	if late > e.interval {
		missed := int64(late / e.interval)
		e.k += missed
		e.stats.add(&e.stats.ticksSkipped, uint64(missed)) // #nosec G115 -- missed > 0
	}
	e.k++
	e.sendRound()
}
