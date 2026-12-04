//go:build nmbprobe && !router

package fulld

import (
	"bytes"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	tclock "nmb/internal/testbed/clock"
)

// The clock of the bed (bed_probe_test.go): the fake clock as the daemon sees it, with notes of
// what the daemon's timers and tickers still owe.

// watchClock is the bed's FakeClock as the daemon sees it: it notes when each timer the daemon
// holds was armed and when it is due. A timer that is due and was armed before the clock's
// present time belongs to a goroutine that has not yet done what the last step asked of it.
type watchClock struct {
	*tclock.FakeClock
	mu     sync.Mutex
	timers map[*watchTimer]armed
	// tickers holds, for each ticker of the daemon, when its next tick is due that its reader
	// has not taken yet.
	tickers map[*watchTicker]clock.Mono
	// resets counts the times a timer was armed again.
	resets atomic.Int64
	// loopGone: the daemon was told to stop. Its loop then runs the stop and takes no tick of
	// its ticker any more, though the ticker lives until the stop is over; a tick that comes due
	// meanwhile is nobody's to take.
	loopGone atomic.Bool
	// read holds, by goroutine, the time each last read from this clock.
	readMu sync.Mutex
	read   map[int64]clock.Mono
}

// Mono is the clock's time; the bed notes which goroutine read which time. A goroutine that
// works out a wait from the time it read and then arms a timer with it means "that long after
// the time I read": when the bed stepped the clock between the two, Reset takes the step off
// the wait, so that the timer fires when its owner meant it to.
func (w *watchClock) Mono() clock.Mono {
	m := w.FakeClock.Mono()
	id := goroutineID()
	w.readMu.Lock()
	w.read[id] = m
	w.readMu.Unlock()
	return m
}

// sinceRead is how far the clock has moved since the calling goroutine last read it.
func (w *watchClock) sinceRead(now clock.Mono) time.Duration {
	id := goroutineID()
	w.readMu.Lock()
	defer w.readMu.Unlock()
	if m, ok := w.read[id]; ok && m.Before(now) {
		return now.Sub(m)
	}
	return 0
}

// goroutineID is the number of the calling goroutine, from the first line of its stack
// ("goroutine 123 [running]:"): the runtime gives it no other way, and the bed needs it only to
// tell the daemon's goroutines apart.
func goroutineID() int64 {
	var buf [64]byte
	line := buf[:runtime.Stack(buf[:], false)]
	line = bytes.TrimPrefix(line, []byte("goroutine "))
	if i := bytes.IndexByte(line, ' '); i > 0 {
		line = line[:i]
	}
	id, _ := strconv.ParseInt(string(line), 10, 64)
	return id
}

// armed is one timer's last arming: when, and when it is due.
type armed struct{ at, due clock.Mono }

type watchTimer struct {
	clock.Timer
	w *watchClock
}

// Advance moves the clock. It holds the lock of the notes, so that a timer is never armed on
// the clock at one time and noted at another.
func (w *watchClock) Advance(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.FakeClock.Advance(d)
}

func (w *watchClock) NewTimer(d time.Duration) clock.Timer {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := &watchTimer{w: w, Timer: w.FakeClock.NewTimer(d)}
	w.note(t, d)
	return t
}

// note writes down the arming of t; the caller holds the lock.
func (w *watchClock) note(t *watchTimer, d time.Duration) {
	now := w.FakeClock.Mono()
	w.timers[t] = armed{at: now, due: now.Add(max(d, 0))}
}

func (t *watchTimer) Reset(d time.Duration) bool {
	t.w.mu.Lock()
	defer t.w.mu.Unlock()
	// the wait counts from the time its owner read, not from a time the bed stepped to since
	d = max(d-t.w.sinceRead(t.w.FakeClock.Mono()), 0)
	t.w.note(t, d)
	t.w.resets.Add(1)
	return t.Timer.Reset(d)
}

func (t *watchTimer) Stop() bool {
	t.w.mu.Lock()
	delete(t.w.timers, t)
	t.w.mu.Unlock()
	return t.Timer.Stop()
}

// watchTicker is a ticker of the daemon (its loop's): the ticks pass through a channel without
// room, so the bed knows when the reader took one. As the clock's own ticker it keeps one tick
// for a slow reader and drops the rest.
type watchTicker struct {
	inner  clock.Ticker
	w      *watchClock
	out    chan time.Time
	done   chan struct{}
	once   sync.Once
	period time.Duration
}

func (w *watchClock) NewTicker(d time.Duration) clock.Ticker {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := &watchTicker{inner: w.FakeClock.NewTicker(d), w: w, out: make(chan time.Time), done: make(chan struct{}), period: d}
	w.tickers[t] = w.FakeClock.Mono().Add(d)
	go t.forward()
	return t
}

// forward hands each tick to the reader and notes that it was taken: the next tick the reader
// owes is the first one after the present time.
func (t *watchTicker) forward() {
	for {
		select {
		case <-t.done:
			return
		case v := <-t.inner.C():
			select {
			case <-t.done:
				return
			case t.out <- v:
				t.taken()
			}
		}
	}
}

func (t *watchTicker) taken() {
	t.w.mu.Lock()
	defer t.w.mu.Unlock()
	due, ok := t.w.tickers[t]
	if !ok {
		return
	}
	for now := t.w.FakeClock.Mono(); !now.Before(due); {
		due = due.Add(t.period)
	}
	t.w.tickers[t] = due
}

func (t *watchTicker) C() <-chan time.Time { return t.out }

func (t *watchTicker) Stop() {
	t.w.mu.Lock()
	delete(t.w.tickers, t)
	t.w.mu.Unlock()
	t.once.Do(func() { close(t.done) })
	t.inner.Stop()
}

func (t *watchTicker) Reset(d time.Duration) {
	t.w.mu.Lock()
	defer t.w.mu.Unlock()
	t.period = d
	t.w.tickers[t] = t.w.FakeClock.Mono().Add(d)
	t.inner.Reset(d)
}

// waiting is how many of the daemon's timers are due and were armed before the present time:
// their owners have not acted on it yet, and of its tickers whose tick is due and not taken. A
// timer armed at the present time with no wait left
// is not counted: its owner saw this time (the probe engine arms a wait of zero while a minute
// or an expiry is due at this very instant, until the clock moves).
func (w *watchClock) waiting() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	now, n := w.FakeClock.Mono(), 0
	for _, a := range w.timers {
		if !now.Before(a.due) && a.at.Before(now) {
			n++
		}
	}
	if w.loopGone.Load() {
		return n // the loop is in its stop and reads no tick any more
	}
	for _, due := range w.tickers {
		if !now.Before(due) {
			n++ // a tick the daemon's loop has not taken yet
		}
	}
	return n
}
