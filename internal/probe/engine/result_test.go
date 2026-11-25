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
