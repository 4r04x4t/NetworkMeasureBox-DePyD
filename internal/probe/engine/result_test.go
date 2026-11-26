package engine

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
	"nmb/internal/probe/sock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// collect makes the bed's engine hand its results to the returned slice.
func (b *bed) collect() *[]result.Result {
	var got []result.Result
	b.e.deps.Result = func(r result.Result) { got = append(got, r) }
	return &got
}

// Package M-02a (brief M02A-R1; KF-0025, KF-0222, KF-0361): every due request gives exactly one
// result, with the outcome the reading counts, stamped with its send time on both clocks; a
// duplicate, a late or a foreign reply gives none.
func TestResultStream(t *testing.T) {
	rnd := rand.New(rand.NewPCG(7, 8)) // #nosec G404 -- a fixed-seed script, the same every run
	behs := []fakeicmp.Behaviour{{Delay: 10 * time.Millisecond}, {Lose: true}, {Delay: 1700 * time.Millisecond},
		{Delay: 5 * time.Millisecond, Duplicate: 1}, {Delay: 5 * time.Millisecond, WrongSeq: true}, {SendErr: syscall.ENETUNREACH},
		{SendErr: syscall.ENOBUFS}, {Delay: 900 * time.Millisecond}}
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, func(int, netip.Addr) fakeicmp.Behaviour { return behs[rnd.IntN(len(behs))] })
	got := b.collect()
	t0, wall0 := b.clk.Mono(), b.clk.Wall().UnixMilli()
	b.run(150 * time.Second)
	b.run(3 * time.Second)
	snap := b.e.Stats().Snapshot()
	n := countResults(t, *got, t0, wall0)
	for i, tr := range snap.Targets {
		want := [4]uint64{result.NotMeasured: tr.NotMeasured, result.Answered: tr.Answered, result.LostTimeout: tr.LostTimeout,
			result.LostUnsendable: tr.LostUnsendable}
		if n[i] != want {
			t.Errorf("target %d: results %v, reading %+v", i, n[i], tr)
		}
		if slices.Contains(want[:], 0) {
			t.Errorf("target %d: the script left an outcome out: %+v", i, tr)
		}
	}
	if snap.Late == 0 || snap.Duplicate == 0 || snap.Foreign == 0 {
		t.Fatalf("the script left a reply kind out: %+v", snap)
	}
	// every request of the 153 s but those still in flight has its one result
	if want := 2*(int(153*time.Second/interval)+1) - b.e.pend.open; len(*got) != want {
		t.Fatalf("%d results, want %d", len(*got), want)
	}
}

// countResults counts the results per target and outcome, and fails the test for one that is
// not stamped with a tick's send time on both clocks or comes twice for one request.
func countResults(t *testing.T, got []result.Result, t0 clock.Mono, wall0 int64) (n [2][4]uint64) {
	t.Helper()
	ticks := map[[2]int64]bool{}
	for _, r := range got {
		n[r.Target][r.Outcome]++
		since := r.TxMono.Sub(t0)
		if since%interval != 0 || r.TxWallMs != wall0+since.Milliseconds() {
			t.Fatalf("result %+v is not stamped with a send time (%v after the start)", r, since)
		}
		key := [2]int64{int64(r.Target), int64(since)}
		if ticks[key] {
			t.Fatalf("two results for target %d's request at %v", r.Target, since)
		}
		ticks[key] = true
	}
	return n
}

// M02A-R1, R3 (REQ-TS-0075): without a socket, and for a request in flight when its socket's
// reader ends, the result is "not measured", never a loss.
func TestResultsOfAProbeFault(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(100*time.Millisecond))
	got := b.collect()
	b.run(time.Millisecond)
	_ = b.r.Close()
	b.deliver()
	if len(*got) != 1 || (*got)[0].Outcome != result.NotMeasured {
		t.Fatalf("reader ended: %+v", *got)
	}
	b = newBed(t, []netip.Addr{targetA}, interval, always(time.Millisecond))
	got = b.collect()
	b.openErr = sock.ErrNotPermitted
	b.e.fams[0].conn, b.e.fams[0].packets = nil, nil
	b.e.start()
	b.run(2 * time.Second)
	if len(*got) != 5 {
		t.Fatalf("no socket: %d results", len(*got))
	}
	for _, r := range *got {
		if r.Outcome != result.NotMeasured || r.TxMono.IsZero() || r.TxWallMs == 0 {
			t.Fatalf("no socket: %+v", r)
		}
	}
}

// outcomes counts the collected results by outcome.
func outcomes(got []result.Result) (n [4]int) {
	for _, r := range got {
		n[r.Outcome]++
	}
	return n
}

// M02A-R1 (round 2, F9): the report sites the stream test does not reach; each due request has
// exactly one result there too. Here: a reply read after the timeout, before the expiry ran, is
// one loss, and the expiry reports no second one.
func TestResultOfALateReply(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(1600*time.Millisecond))
	got := b.collect()
	b.run(time.Millisecond)
	first := b.clk.Mono().Add(-time.Millisecond)
	if b.e.OldestInFlight(0) != first || !b.e.OldestInFlight(1).IsZero() {
		t.Fatalf("in flight: %v", b.e.OldestInFlight(0).Sub(first))
	}
	b.clk.Advance(1600 * time.Millisecond)
	b.deliver()
	if n := outcomes(*got); len(*got) != 1 || n[result.LostTimeout] != 1 || (*got)[0].TxMono != first {
		t.Fatalf("late reply: %+v", *got)
	}
	b.e.onTimer()
	if n := outcomes(*got); n[result.LostTimeout] != 1 || b.e.OldestInFlight(0) == first {
		t.Fatalf("the expiry reported the request again, or it is still in flight: %+v", *got)
	}
}

// A slot overwritten while its request is pending (not reachable within the table's size): the
// old request is lost, once.
func TestResultOfAnOverwrittenSlot(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(time.Second))
	got := b.collect()
	b.run(time.Millisecond)
	var old pending
	for _, s := range b.e.pend.slots {
		if s.state == slotPending {
			old = s
		}
	}
	again := old
	again.counter, again.txMono = old.counter+1, b.clk.Mono()
	b.e.track(0, again.acc, again)
	if len(*got) != 1 || (*got)[0].Outcome != result.LostTimeout || (*got)[0].TxMono != old.txMono {
		t.Fatalf("overwritten slot: %+v", *got)
	}
	if n := b.e.Stats().Snapshot().PendingOverwritten; n != 1 || b.e.OldestInFlight(0) != again.txMono {
		t.Fatalf("%d overwritten", n)
	}
}

// An echo request that cannot be built is not measured.
func TestResultOfABuildError(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(time.Millisecond))
	got := b.collect()
	b.e.targets[0].fam = 99
	b.e.sendOne(0)
	if n := outcomes(*got); len(*got) != 1 || n[result.NotMeasured] != 1 || (*got)[0].TxMono.IsZero() {
		t.Fatalf("build error: %+v", *got)
	}
}

// M02A-R1 (round 2, F9): a due request that the minute's buffer cannot hold is not sent and is
// reported as not measured, one result each; with them every tick has its result.
func TestResultOverCapacity(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(5*time.Millisecond))
	got := b.collect()
	t0, wall0 := b.clk.Mono(), b.clk.Wall().UnixMilli()
	b.run(50 * time.Second)
	before := len(*got)
	countResults(t, *got, t0, wall0)
	b.clk.StepWall(-40 * time.Second)
	b.run(70 * time.Second)
	s := b.e.Stats().Snapshot()
	n := outcomes((*got)[before:])
	if s.OverCapacity == 0 || uint64(n[result.NotMeasured]) != s.OverCapacity { // #nosec G115 -- a count of one run
		t.Fatalf("over capacity %d, not measured results %d", s.OverCapacity, n[result.NotMeasured])
	}
	// one result per tick of the 120 s, but for the request still in flight
	if want := int(120*time.Second/interval) + 1 - b.e.pend.open; len(*got) != want {
		t.Fatalf("%d results, want %d", len(*got), want)
	}
}

// R2-2: OldestInFlight is the oldest of a target's requests in flight, not the newest and not
// another target's.
func TestOldestInFlightOfSeveral(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, always(1400*time.Millisecond))
	t0 := b.clk.Mono()
	b.run(1100 * time.Millisecond) // rounds at 0, 500 and 1000 ms are in flight
	if got := b.e.OldestInFlight(0).Sub(t0); b.e.pend.open != 6 || got != 0 || !b.e.OldestInFlight(1).After(t0.Add(-1)) {
		t.Fatalf("%d in flight, the oldest of the first target sent %v after the start", b.e.pend.open, got)
	}
	b.run(400 * time.Millisecond) // the round of 0 ms is answered at 1400 ms
	if got := b.e.OldestInFlight(0).Sub(t0); got != 500*time.Millisecond {
		t.Fatalf("after the first answer: the oldest was sent %v after the start", got)
	}
}

// R2-2: when a socket ends, each of its requests in flight is resolved before it is reported:
// the reader of the result that asks for the oldest request in flight is not told the request
// that was just reported, nor one before it.
func TestVoidedRequestIsResolvedBeforeItsResult(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(1400*time.Millisecond))
	b.run(600 * time.Millisecond) // two requests in flight
	var stale int
	var got []result.Result
	b.e.deps.Result = func(r result.Result) {
		got = append(got, r)
		if p := b.e.OldestInFlight(r.Target); !p.IsZero() && !p.After(r.TxMono) {
			stale++
		}
	}
	_ = b.r.Close()
	b.deliver()
	if len(got) != 2 || got[0].Outcome != result.NotMeasured || got[1].Outcome != result.NotMeasured || stale != 0 {
		t.Fatalf("results %+v, %d of them with themselves or an older request still in flight", got, stale)
	}
}

// Package M-02a-fix2: InFlightAfter walks a target's requests in flight in send order, so a
// reader can tell a hole in the sends from requests that are only not answered yet.
func TestInFlightAfter(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, always(1400*time.Millisecond))
	t0 := b.clk.Mono()
	b.run(1100 * time.Millisecond) // rounds at 0, 500 and 1000 ms are in flight
	var got []time.Duration
	for at := t0.Add(-time.Nanosecond); ; {
		next := b.e.InFlightAfter(0, at)
		if next.IsZero() {
			break
		}
		got, at = append(got, next.Sub(t0)), next
	}
	if len(got) != 3 || got[0] != 0 || got[1] != 500*time.Millisecond || got[2] != time.Second {
		t.Fatalf("target 0 in flight after the start: %v", got)
	}
	if first := b.e.InFlightAfter(1, t0.Add(-time.Nanosecond)); !first.After(t0.Add(-1)) || first.Sub(t0) >= 500*time.Millisecond {
		t.Fatalf("target 1's first: %v after the start", first.Sub(t0))
	}
	b.run(400 * time.Millisecond) // the round of 0 ms is answered at 1400 ms
	if next := b.e.InFlightAfter(0, t0.Add(-time.Nanosecond)); next.Sub(t0) != 500*time.Millisecond {
		t.Fatalf("after the first answer: %v", next.Sub(t0))
	}
}
