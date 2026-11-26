package outage

import (
	"sort"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
	tbclock "nmb/internal/testbed/clock"
)

// The test bed: scripted outcome streams on a FakeClock, handed to the detector in the order
// M-01's engine knows them: an answer, a refused send and a request that was not measured at
// once, a timeout echoTimeout after its send.

const echoTimeout = 1500 * time.Millisecond

var bedStart = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

// clockMono is the clock's instant, named for the tests' structs.
type clockMono = clock.Mono

type seen struct {
	at time.Duration // since the bed's start, when the event was made
	ev Event
}

type bed struct {
	t        *testing.T
	clk      *tbclock.FakeClock
	d        *Detector
	interval time.Duration
	origin   clock.Mono
	queue    []queued
	events   []seen
}

type queued struct {
	due clock.Mono
	r   result.Result
}

func newBed(t *testing.T, interval, threshold time.Duration, roles ...Role) *bed {
	t.Helper()
	b := &bed{t: t, clk: tbclock.New(bedStart, nil), interval: interval}
	b.origin = b.clk.Mono()
	b.d = b.detector(threshold, roles...)
	return b
}

// detector makes a detector as a start of the probe at the bed's present time would.
func (b *bed) detector(threshold time.Duration, roles ...Role) *Detector {
	boot, ok := b.clk.Boot()
	d := New(Config{Roles: roles, Threshold: threshold, MaxGap: 3 * b.interval, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: ok, InFlight: b.inFlight,
		InFlightAfter: b.inFlightAfter})
	if d == nil {
		b.t.Fatal("no detector")
	}
	return d
}

func (b *bed) now() time.Duration { return b.clk.Mono().Sub(b.origin) }

// rel is a wall time in ms since the bed's start.
func rel(ts int64) int64 { return ts - bedStart.UnixMilli() }

// inFlight is Config.InFlight: the target's oldest request still waiting in the bed's queue.
func (b *bed) inFlight(target int) clock.Mono {
	var oldest clock.Mono
	for _, q := range b.queue {
		if q.r.Target == target && (oldest.IsZero() || q.r.TxMono.Before(oldest)) {
			oldest = q.r.TxMono
		}
	}
	return oldest
}

// inFlightAfter is Config.InFlightAfter: the target's earliest request sent after the time
// given that still waits in the bed's queue.
func (b *bed) inFlightAfter(target int, after clock.Mono) clock.Mono {
	var next clock.Mono
	for _, q := range b.queue {
		if q.r.Target == target && q.r.TxMono.After(after) && (next.IsZero() || q.r.TxMono.Before(next)) {
			next = q.r.TxMono
		}
	}
	return next
}

func (b *bed) feed(r result.Result) {
	if ev, ok := b.d.Feed(r); ok {
		b.events = append(b.events, seen{at: b.now(), ev: ev})
	}
}

// deliver hands over the outcomes that are known by now, oldest first.
func (b *bed) deliver() {
	now := b.clk.Mono()
	sort.SliceStable(b.queue, func(i, j int) bool { return b.queue[i].due.Before(b.queue[j].due) })
	for len(b.queue) > 0 && !b.queue[0].due.After(now) {
		r := b.queue[0].r
		b.queue = b.queue[1:]
		b.feed(r)
	}
}

// play runs the rows, one string per target and one letter per tick: A answered, T lost by
// timeout, U lost unsendable, N not measured, L answered after 1.4 s, '.' no request at all. The clock stands one
// interval after the last tick when it returns.
func (b *bed) play(rows ...string) {
	b.t.Helper()
	for k := 0; k < len(rows[0]); k++ {
		b.deliver()
		for i, row := range rows {
			b.send(i, row[k])
		}
		b.clk.Advance(b.interval)
	}
	b.deliver()
}

func (b *bed) send(i int, what byte) {
	r := result.Result{Target: i, TxMono: b.clk.Mono(), TxWallMs: b.clk.Wall().UnixMilli()}
	switch what {
	case 'A':
		r.Outcome = result.Answered
	case 'U':
		r.Outcome = result.LostUnsendable
	case 'N':
		r.Outcome = result.NotMeasured
	case 'T':
		r.Outcome = result.LostTimeout
		b.queue = append(b.queue, queued{due: r.TxMono.Add(echoTimeout), r: r})
		return
	case 'L': // answered late, 100 ms before the timeout
		r.Outcome = result.Answered
		b.queue = append(b.queue, queued{due: r.TxMono.Add(echoTimeout - 100*time.Millisecond), r: r})
		return
	case '.':
		return
	default:
		b.t.Fatalf("script letter %q", what)
	}
	b.feed(r)
}

// idle moves the clock with no request at all, handing over what becomes known.
func (b *bed) idle(d time.Duration) {
	b.clk.Advance(d)
	b.deliver()
}

func rep(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

// kinds is the events' kinds in order, as letters: O opened, C closed, R resumed.
func (b *bed) kinds() string {
	out := ""
	for _, s := range b.events {
		out += string("?OCR"[s.ev.Kind])
	}
	return out
}

func (b *bed) want(kinds string) {
	b.t.Helper()
	if got := b.kinds(); got != kinds {
		b.t.Fatalf("events %q, want %q: %+v", got, kinds, b.events)
	}
}
