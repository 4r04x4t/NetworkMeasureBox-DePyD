package clock

import (
	"container/heap"
	"math"
	"time"
)

// entry is one pending timer, ticker, AfterFunc, Sleep or context deadline.
type entry struct {
	due    int64 // elapsed count at which it fires
	seq    uint64
	period int64 // > 0 for a ticker
	index  int   // place in the heap, -1 when not pending
	fire   func(wall time.Time)
	// unread reports, for a ticker, that its channel still holds a tick: the ticks due before
	// the reader takes it would be dropped, so Advance moves past them in one step.
	unread func() bool
}

// timerHeap orders entries by due time, ties by creation order.
type timerHeap []*entry

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if h[i].due != h[j].due {
		return h[i].due < h[j].due
	}
	return h[i].seq < h[j].seq
}
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *timerHeap) Push(x any) {
	e := x.(*entry)
	e.index = len(*h)
	*h = append(*h, e)
}
func (h *timerHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	old[len(old)-1] = nil
	*h = old[:len(old)-1]
	e.index = -1
	return e
}

// addLocked schedules e to fire after d. A d of zero or less fires at once, as Go's timers do.
func (c *FakeClock) addLocked(e *entry, d time.Duration) {
	c.seq++
	e.seq = c.seq
	e.index = -1
	if d <= 0 {
		e.fire(c.wall)
		if e.period <= 0 {
			c.notifyLocked()
			return
		}
		d = time.Duration(e.period)
	}
	e.due = dueAfter(c.elapsed, int64(d))
	heap.Push(&c.timers, e)
	c.notifyLocked()
}

// removeLocked takes e off the schedule and reports whether it was pending.
func (c *FakeClock) removeLocked(e *entry) bool {
	if e.index < 0 {
		return false
	}
	heap.Remove(&c.timers, e.index)
	c.notifyLocked()
	return true
}

// dueAfter is el + d, saturated at the largest elapsed count. The clock can never reach that count
// (roomLocked), so an entry that far away is never due, as Go's own timers saturate their when.
func dueAfter(el, d int64) int64 {
	if d > math.MaxInt64-el {
		return math.MaxInt64
	}
	return el + d
}

// roomLocked is how far the clock can still move. The elapsed count, CLOCK_MONOTONIC and
// CLOCK_BOOTTIME are int64 nanoseconds and none of them may wrap (Mono would then go negative).
func (c *FakeClock) roomLocked() time.Duration {
	top := c.elapsed + int64(c.suspended) + max(0, int64(c.bootBase), int64(c.monoBase))
	return time.Duration(math.MaxInt64 - top)
}

// refuseOverflowLocked panics when a step of d would take a count past its int64 range (about
// 292 years in all): a programming error of the test, reported at the call that makes it.
func (c *FakeClock) refuseOverflowLocked(op string, d time.Duration) {
	if d > c.roomLocked() {
		panic("clock: " + op + " beyond the clock's range: elapsed, CLOCK_MONOTONIC and CLOCK_BOOTTIME are int64 nanoseconds")
	}
}

// moveToLocked moves in-process time (and the wall with it) to the elapsed count el.
func (c *FakeClock) moveToLocked(el int64) {
	c.wall = c.wall.Add(time.Duration(el - c.elapsed))
	c.elapsed = el
}

// Advance moves time forward by d: Mono, Monotonic, Boottime and the wall. Every timer due on
// the way fires in order, each at its own instant: the wall time it delivers, and the readings
// while it fires, are its due time. AfterFunc functions are started in due order, each on its own
// goroutine, so they may run at the same time and see later readings. A negative d is a
// programming error and panics.
func (c *FakeClock) Advance(d time.Duration) {
	if d < 0 {
		panic("clock: Advance with a negative duration; use StepWall for a backward wall step")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuseOverflowLocked("Advance", d)
	target := c.elapsed + int64(d)
	for len(c.timers) > 0 && c.timers[0].due <= target {
		e := c.timers[0]
		c.moveToLocked(e.due)
		if e.period <= 0 {
			heap.Pop(&c.timers)
			e.fire(c.wall)
			continue
		}
		e.fire(c.wall)
		e.due = nextTick(e, target)
		heap.Fix(&c.timers, 0)
	}
	c.moveToLocked(target)
	c.notifyLocked()
}

// nextTick is a ticker's next due time after it fired. While its tick is unread, every tick up
// to target would be dropped (no backlog), so the next due is the first one after target: an
// Advance costs one step per ticker, not one per period. A reader that takes the tick from
// another goroutine during Advance races the Advance, as it would race a real ticker.
func nextTick(e *entry, target int64) int64 {
	next := dueAfter(e.due, e.period)
	if next <= target && e.unread != nil && e.unread() {
		next = dueAfter(next+(target-next)/e.period*e.period, e.period)
	}
	return next
}

// Suspend is a suspend of d: Boottime and the wall move, Mono and Monotonic do not, and no timer
// fires (F-04d 4.9.5: in-process durations exclude a suspension, boot-stamp ages include it).
func (c *FakeClock) Suspend(d time.Duration) {
	if d < 0 {
		panic("clock: Suspend with a negative duration")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuseOverflowLocked("Suspend", d)
	c.suspended += d
	c.wall = c.wall.Add(d)
}

// StepWall moves only the wall, forward or backward (an NTP step, a WSL jump, a Pi without a
// battery booting in 1970). No timer fires. A step of more than 1 s is sent on ClockSteps.
func (c *FakeClock) StepWall(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(d)
	if d <= stepThreshold && d >= -stepThreshold {
		return
	}
	bs, _ := c.bootLocked()
	select {
	case c.steps <- Step{Delta: d, Wall: c.wall, Boot: bs}:
	default:
		c.stepsDropped++
	}
}

// NewBoot is a reboot: a new boot id, Boottime and Monotonic back to uptime, every pending timer
// dropped (the process that owned them is gone). The wall is kept. A new FakeClock per simulated
// process is the normal use; Sleep callers of the old boot stay blocked.
func (c *FakeClock) NewBoot(uptime time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bootN++
	c.bootKnown = true
	c.bootBase = uptime - time.Duration(c.elapsed)
	c.monoBase = c.bootBase
	c.suspended = 0
	for _, e := range c.timers {
		e.index = -1
	}
	c.timers = nil
	c.notifyLocked()
}

// Pending is the number of scheduled timers, tickers, AfterFuncs, sleeps and deadlines.
func (c *FakeClock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// Waiters is the number of goroutines blocked in Sleep.
func (c *FakeClock) Waiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiters
}

// notifyLocked wakes everyone waiting in BlockUntil*.
func (c *FakeClock) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}
