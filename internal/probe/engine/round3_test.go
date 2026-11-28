package engine

import (
	"context"
	"math/rand/v2"
	"net/netip"
	"sync"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/echo"
	"nmb/internal/probe/minute"
	fakeclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// M-01 round 3, finding 4 (brief 3.6.1): a stop 0.5 s after a minute boundary keeps the minute
// that is over: Run resolves the requests in flight, emits the finished minute and returns; the
// minute still open is not written.
func TestStopKeepsTheFinishedMinute(t *testing.T) {
	clk := fakeclock.New(start, time.UTC)
	r := fakeicmp.New(clk, echo.V4, 64, always(15*time.Millisecond))
	var mu sync.Mutex
	var out []minute.Summary
	e, err := New(Config{Targets: []netip.Addr{targetA}, Interval: interval}, Deps{Clock: clk,
		Open:   func(echo.Family) (Conn, error) { return r, nil },
		Random: func([]byte) error { return nil },
		Emit:   func(s minute.Summary) { mu.Lock(); out = append(out, s); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	const step = 5 * time.Millisecond
	advance := func(d time.Duration) {
		for el := time.Duration(0); el < d; el += step {
			if err := clk.BlockUntilPending(1, 0); err != nil {
				t.Fatal(err)
			}
			clk.Advance(step)
			r.Deliver()
			waitIdle(t, e, len(r.Requests()))
		}
	}
	advance(time.Minute + 500*time.Millisecond) // 12:01:00.5
	cancel()
	if err := stopRun(t, clk, r, done); err != context.Canceled {
		t.Fatalf("Run returned %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(out) != 1 || out[0].Minute != start.Unix()/60 || out[0].Sent != 120 || out[0].Lost != 0 {
		t.Fatalf("minutes at the stop: %+v", out)
	}
}

// Plant late-read-accepted: a reply read after the timeout, before the expiry ran, is late and
// its request lost; never an answer.
func TestLateReadIsNotAnAnswer(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(1600*time.Millisecond))
	b.run(time.Millisecond) // the first request is out
	b.clk.Advance(1600 * time.Millisecond)
	b.deliver() // the reply is read; the engine's timer has not run
	s := b.e.Stats().Snapshot()
	if s.Late != 1 || s.Targets[0].Answered != 0 || s.Targets[0].LostTimeout != 1 {
		t.Fatalf("%+v", s)
	}
}

// Plant token-counter-unchecked: a reply with the right sequence, nonce and generation but
// another request counter is foreign, and the request lost.
func TestWrongCounterIsForeign(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, onlyAt(3, fakeicmp.Behaviour{Delay: 5 * time.Millisecond, WrongCounter: true},
		fakeicmp.Behaviour{Delay: 5 * time.Millisecond}))
	b.run(time.Minute + 2*time.Second)
	ms := b.minutesOf(0)
	if s := b.e.Stats().Snapshot(); len(ms) != 1 || ms[0].Lost != 1 || s.Foreign != 1 {
		t.Fatalf("%+v %+v", ms, s)
	}
}

// Finding 7: sent is always the sum of the outcomes (answered, lost by timeout, lost unsendable)
// and the requests in flight, under a mixed script with late, lost, duplicated, foreign and
// refused requests and a forward step of the wall clock with requests in flight; the minutes'
// own counts add up the same way.
func TestOutcomesAddUp(t *testing.T) {
	rnd := rand.New(rand.NewPCG(5, 6)) // #nosec G404 -- a fixed-seed script, the same every run
	behs := []fakeicmp.Behaviour{{Delay: 10 * time.Millisecond}, {Lose: true}, {Delay: 1700 * time.Millisecond},
		{Delay: 5 * time.Millisecond, Duplicate: 1}, {Delay: 5 * time.Millisecond, WrongSeq: true}, {SendErr: syscall.ENETUNREACH},
		{SendErr: syscall.ENOBUFS}, {Delay: 900 * time.Millisecond}}
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, func(int, netip.Addr) fakeicmp.Behaviour { return behs[rnd.IntN(len(behs))] })
	b.run(150 * time.Second)
	b.clk.StepWall(90 * time.Second)
	b.run(130 * time.Second)
	s := b.e.Stats().Snapshot()
	var sent, outcomes uint64
	for _, tr := range s.Targets {
		sent += tr.Sent
		outcomes += tr.Answered + tr.LostTimeout + tr.LostUnsendable
	}
	if sent != outcomes+uint64(b.e.pend.open) { // #nosec G115 -- a count
		t.Fatalf("sent %d, outcomes %d, in flight %d: %+v", sent, outcomes, b.e.pend.open, s)
	}
	for _, m := range b.out {
		if m.Lost != m.LostTimeout+m.LostUnsendable || m.Lost > m.Sent {
			t.Fatalf("minute %+v", m)
		}
	}
}

// Finding 8: the reader of the socket ends with a request in flight: the request is not
// measured (out of sent and out of its minute), never lost by timeout.
func TestReaderEndIsNotMeasured(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(100*time.Millisecond))
	b.run(time.Millisecond)
	_ = b.r.Close()
	b.deliver()
	s := b.e.Stats().Snapshot()
	if tr := s.Targets[0]; tr.Sent != 0 || tr.NotMeasured != 1 || tr.LostTimeout != 0 || s.Sockets[0].Open {
		t.Fatalf("%+v", s)
	}
	if b.e.targets[0].acc[0].NotMeasured+b.e.targets[0].acc[1].NotMeasured != 1 {
		t.Fatal("the minute does not count the request as not measured")
	}
}

// Finding 5: a wall clock that goes back 40 s stretches a minute past its buffer: the requests
// it cannot hold are not sent (dropped, counted), so no reply comes back as foreign.
func TestFullMinuteDoesNotSend(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(5*time.Millisecond))
	b.run(50 * time.Second)
	b.clk.StepWall(-40 * time.Second)
	b.run(70 * time.Second)
	s := b.e.Stats().Snapshot()
	var dropped int
	for _, m := range b.out {
		dropped += m.Dropped
	}
	if s.OverCapacity == 0 || s.Foreign != 0 || dropped == 0 {
		t.Fatalf("over capacity %d, foreign %d, dropped in minutes %d", s.OverCapacity, s.Foreign, dropped)
	}
}

// Plant cut-ignore-inflight: after a forward step of the wall clock the engine's timer runs while
// a request is in flight; the minute waits for it, and its reply is an answer in that minute.
func TestForwardStepWaitsForInFlight(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(30*time.Millisecond))
	b.run(10 * time.Second)
	b.run(10 * time.Millisecond) // the request of 12:00:10 is out, its reply due at 10.03
	b.clk.StepWall(3 * time.Hour)
	b.e.onTimer() // the wall says the minute is long over
	b.run(25 * time.Millisecond)
	b.run(2 * time.Second)
	ms := b.minutesOf(0)
	if len(ms) != 1 || ms[0].Lost != 0 || ms[0].Sent != 21 || b.e.Stats().Snapshot().Late != 0 {
		t.Fatalf("%+v", ms)
	}
}

// A router without a route sends 8 failing requests a second: the failure path allocates
// nothing (the errno's code included).
func TestFailedSendAllocatesNothing(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, func(int, netip.Addr) fakeicmp.Behaviour {
		return fakeicmp.Behaviour{SendErr: syscall.ENETUNREACH}
	})
	b.run(time.Second)
	if n := testing.AllocsPerRun(50, func() { b.e.sendRound() }); n != 0 {
		t.Fatalf("%v allocations per round of failed sends", n)
	}
}

// M-01 micro-round N1 (brief 3.6.2, REQ-CL-0152, F-04b sent >= 1): a minute in which every send
// failed locally (ENOBUFS: no sample) is not emitted, as no minute is without a socket; its gaps
// stay in the counters and in the reading's latest minute, and probe_minutes does not count it.
// The next minute with samples is emitted again (its first 2 s still failed: run ends there).
func TestMinuteWithoutSamplesIsAbsent(t *testing.T) {
	failing := true
	var mu sync.Mutex
	script := func(int, netip.Addr) fakeicmp.Behaviour {
		mu.Lock()
		defer mu.Unlock()
		if failing {
			return fakeicmp.Behaviour{SendErr: syscall.ENOBUFS}
		}
		return fakeicmp.Behaviour{Delay: time.Millisecond}
	}
	b := newBed(t, []netip.Addr{targetA}, interval, script)
	b.run(time.Minute + 2*time.Second)
	snap := b.e.Stats().Snapshot()
	tr := snap.Targets[0]
	if ms := b.minutesOf(0); len(ms) != 0 {
		t.Fatalf("a minute without samples was emitted: %+v", ms)
	}
	if !tr.HasLast || tr.Last.Sent != 0 || tr.Last.NotMeasured != 120 || tr.NotMeasured < 120 || snap.Minutes != 0 {
		t.Fatalf("reading %+v, minutes %d", tr, snap.Minutes)
	}
	mu.Lock()
	failing = false
	mu.Unlock()
	b.run(time.Minute)
	ms := b.minutesOf(0)
	if len(ms) != 1 || ms[0].Sent < 1 || ms[0].Sent+ms[0].NotMeasured != 120 || b.e.Stats().Snapshot().Minutes != 1 {
		t.Fatalf("the next minute: %+v", ms)
	}
}
