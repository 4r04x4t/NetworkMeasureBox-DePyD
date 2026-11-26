package outage

import (
	"math/rand/v2"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Package M-02a-fix1 (KF-0500, KF-0501; found on the real router, device test 7 part 3): the
// requests sent in the last echo timeout before the first answer are still in flight when the
// outage ends, and time out after it. They are losses of the runs that made the outage: no
// new episode of the target, and they are in the row's lost_timeout.

// fix1Stream is the device's case: four public targets every 500 ms, all lost by timeout for
// lost ticks, then answering. The request of the tick of the first answer is answered at once
// while those of the 1.0 s and 0.5 s before (and, at the same instant, of the 1.5 s before)
// are pending and time out later.
func fix1Stream(t *testing.T, lost int) *bed {
	t.Helper()
	b := newBed(t, half, 15*time.Second, Public, Public, Public, Public)
	row := rep("A", 4) + rep("T", lost) + rep("A", 8)
	b.play(row, row, row, row)
	b.idle(echoTimeout)
	b.want("OC")
	return b
}

// Fault A: one outage is one line macro and one macro episode of each target, and nothing more.
func TestLateTimeoutsAreNoNewEpisode(t *testing.T) {
	for _, lost := range []int{120, 156} {
		b := fix1Stream(t, lost)
		if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: 4}) {
			t.Errorf("%d ticks lost: counts %+v, want 1 outage, 1 line macro, 4 target macro and no micro", lost, c)
		}
	}
}

// Fault B: the row counts every request sent before the outage's end and lost; the end is
// the send time of the first answer, and the row is made when the last of them is known, one
// echo timeout after the end at most.
func TestRowCountsTheLossesInFlightAtTheEnd(t *testing.T) {
	const lost = 120
	b := fix1Stream(t, lost)
	closed := b.events[1]
	end := time.Duration(4+lost) * half
	row := closed.ev.Row
	if row.LostTimeout != 4*lost || row.LostUnsendable != 0 {
		t.Errorf("row lost_timeout %d lost_unsendable %d, want %d and 0", row.LostTimeout, row.LostUnsendable, 4*lost)
	}
	if rel(row.StartTS) != 2000 || rel(row.EndTS) != end.Milliseconds() || row.DurationMs != end.Milliseconds()-2000 || row.DurationSrc != SrcMono {
		t.Errorf("row %+v, want it from 2000 ms to %v", row, end)
	}
	if closed.at < end || closed.at > end+echoTimeout {
		t.Errorf("the row was made at %v, want within one echo timeout after %v", closed.at, end)
	}
}

// A burst of two or three timeouts of one target is one micro episode, whatever the order in
// which the answer after it and the timeouts become known.
func TestLateBurstIsOneEpisode(t *testing.T) {
	for _, burst := range []string{"T", "TT", "TTT", "TTTT", "TTTTTT"} {
		b := newBed(t, half, thr, Public, Public)
		b.play("AA"+burst+"AAAAAA", rep("A", 8+len(burst)))
		b.idle(echoTimeout)
		if c := b.d.Counts(); c != (Counts{TargetMicro: 1}) {
			t.Errorf("burst %q: counts %+v, want one target micro episode", burst, c)
		}
	}
	// two bursts with an answer between them are two episodes
	b := newBed(t, half, thr, Public)
	b.play("AATTATTAAAAAA")
	b.idle(echoTimeout)
	if c := b.d.Counts(); c.TargetMicro != 2 || c.TargetMacro != 0 {
		t.Errorf("two bursts: counts %+v, want two", c)
	}
	// a timeout sent before the answer that came before a counted run is not of that run: the
	// loss of 250 ms, an answer, the refused send of 750 ms, an answer; the timeout is known last
	b = newBed(t, half/2, thr, Public, Public)
	b.play("ATAUAAAAAAAA", rep("A", 12))
	b.idle(echoTimeout)
	if c := b.d.Counts(); c.TargetMicro != 2 || c.TargetMacro != 0 {
		t.Errorf("a loss before the run's own span: counts %+v, want two episodes", c)
	}
}

// While the row waits, the outage is over for everything but the row: the line is up, no
// outage is open, and the state file still holds it (a daemon that dies now ends it again at
// the next start, rather than losing it). Flush hands the row over as it stands.
func TestHeldRow(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	row := rep("T", 40) + "A"
	b.play(row, row) // the clock stands at 20.5 s, the answers were sent at 20.0 s
	b.want("O")
	if _, open := b.d.Open(); open || b.d.LineState(b.clk.Mono()) != LineUp {
		t.Fatalf("open %v, line %s", open, b.d.LineState(b.clk.Mono()))
	}
	e, ok := b.d.Entry()
	if !ok || rel(e.StartTS) != 0 || e.LostTimeout != 2*38 {
		t.Fatalf("state entry %+v %v", e, ok)
	}
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: 2}) {
		t.Fatalf("counts %+v", c)
	}
	b.deliver() // 20.5 s: the timeouts of 19.0 s are known; those of 19.5 s are still to come
	b.send(0, 'A')
	b.send(1, 'A')
	b.want("O")
	ev, ok := b.d.Flush()
	if !ok || ev.Kind != Closed || ev.Row.LostTimeout != 2*39 || ev.Row.DurationMs != 20_000 || ev.Row.End != "" {
		t.Fatalf("flushed %+v %v", ev, ok)
	}
	if _, again := b.d.Flush(); again {
		t.Fatal("flushed twice")
	}
	if _, ok := b.d.Entry(); ok {
		t.Fatal("the state still holds the outage after its row")
	}
	b.idle(echoTimeout)
	b.want("O") // the last timeouts make no second row
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: 2}) {
		t.Fatalf("counts %+v", c)
	}
}

// Losses of the other kind and of other runs: a refused send before the end is in the row as
// lost_unsendable; a loss sent at or after the end is not in the row; a gateway's loss never is.
func TestHeldRowCountsOnlyItsOwnLosses(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public, Public)
	// target 1 answers at 20.0 s; target 2 is refused at 19.0 and 19.5 s (known at once, in
	// the row before the end) and at 20.0 s (the end itself, known while the row waits: not
	// in it), and lost by timeout until 21.0 s
	b.play(rep("T", 44), rep("T", 40)+"AAAA", rep("T", 38)+"UUUTTA")
	b.idle(echoTimeout)
	b.want("OC")
	row := b.events[1].ev.Row
	if row.DurationMs != 20_000 || row.LostTimeout != 40+38 || row.LostUnsendable != 2 {
		t.Fatalf("row %+v, want 78 timeouts and 2 refused sends", row)
	}
	if c := b.d.Counts(); c.Outages != 1 || c.TargetMicro != 0 || c.TargetMacro != 2 {
		t.Fatalf("counts %+v", c)
	}
}

// An engine that never says its requests are resolved does not keep the row for ever: a
// result sent more than the gap bound and 2 s after the end hands it over.
func TestHeldRowIsBounded(t *testing.T) {
	b := newBed(t, half, thr, Public)
	var stuck clock.Mono
	boot, _ := b.clk.Boot()
	b.d = New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: true,
		InFlight: func(target int) clock.Mono {
			if !stuck.IsZero() {
				return stuck
			}
			return b.inFlight(target)
		}})
	b.play(rep("T", 40) + "A") // ended at 20.0 s
	stuck = b.origin.Add(19 * time.Second)
	b.idle(echoTimeout) // 22.0 s
	b.play("AAA")       // sent at 22.0, 22.5 and 23.0 s
	b.want("O")
	b.play("AA") // 23.5 s is the bound itself, 24.0 s is past it
	b.want("OC")
	if c := b.events[1]; c.at != 24*time.Second || c.ev.Row.DurationMs != 20_000 || c.ev.Row.LostTimeout != 40 {
		t.Fatalf("close %+v", c)
	}
}

// A target that answered inside the outage (an answer sent before the outage's end and known
// after it: the end is the first answer that becomes known, brief D13) has left the runs that
// made the outage: its losses sent after that answer are not in the row, whether they become
// known while it is in a new run (ended false) or after that run has ended too.
func TestHeldRowLeavesOutWhatFollowedAnAnswer(t *testing.T) {
	for _, ended := range []bool{false, true} {
		b := newBed(t, half, thr, Public, Public)
		b.play(rep("T", 40), rep("T", 40)) // 20.0 s; the last requests were sent at 19.5 s
		b.send(0, 'A')                     // the end: 20.0 s
		b.want("O")
		early := b.origin.Add(19250 * time.Millisecond)
		b.feed(result.Result{Target: 1, Outcome: result.Answered, TxMono: early, TxWallMs: bedStart.UnixMilli() + 19250})
		b.clk.Advance(half) // 20.5 s: the timeouts of 19.0 s
		b.deliver()
		b.send(0, 'A')
		b.send(1, 'U')
		if ended {
			b.send(1, 'A') // target 1's new run is over before its loss of 19.5 s is known
		}
		b.want("O")
		b.idle(half) // 21.0 s: the timeouts of 19.5 s
		b.want("OC")
		if row := b.events[1].ev.Row; row.DurationMs != 20_000 || row.LostTimeout != 40+39 || row.LostUnsendable != 0 {
			t.Errorf("ended %v: row %+v, want 79 timeouts: target 1's loss of 19.5 s followed its answer", ended, row)
		}
	}
}

// The property behind both faults, over 200 scripted outages of one to four targets that go
// down and come back at different ticks, lost by timeout and by refused sends in any mix: the
// row counts exactly the losses sent before the end, by kind, and the outage is one line
// macro episode and one macro episode of each target.
func TestRowAndEpisodesOfRandomOutages(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		o := scriptOutage(seed)
		b := newBed(t, half, thr, make([]Role, len(o.rows))...)
		b.play(o.rows...)
		b.idle(echoTimeout)
		b.want("OC")
		row := b.events[1].ev.Row
		if row.LostTimeout != o.timeouts || row.LostUnsendable != o.refused || rel(row.StartTS) != o.start*500 || rel(row.EndTS) != o.end*500 {
			t.Fatalf("seed %d: row %+v, want %+v", seed, row, o)
		}
		if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: uint64(len(o.rows))}) {
			t.Fatalf("seed %d: counts %+v, want one macro episode of each target of %+v", seed, c, o)
		}
	}
}

// scripted is one outage's stream and what its row must say (start and end in ticks).
type scripted struct {
	rows              []string
	start, end        int64
	timeouts, refused int64
}

// scriptOutage: every target answers for 2 to 6 ticks, is lost for 42 to 61 and answers again.
func scriptOutage(seed uint64) scripted {
	rnd := rand.New(rand.NewPCG(seed, 7)) // #nosec G404 -- a fixed-seed script, the same every run
	n := 1 + rnd.IntN(4)
	lead, back := make([]int, n), make([]int, n)
	start, end, length := 0, 1<<30, 0
	for i := range n {
		lead[i] = 2 + rnd.IntN(5)
		back[i] = lead[i] + 42 + rnd.IntN(20)
		start, end, length = max(start, lead[i]), min(end, back[i]), max(length, back[i]+8)
	}
	closer := 0 // the first target, in sending order, that answers at the end
	for back[closer] != end {
		closer++
	}
	o := scripted{rows: make([]string, n), start: int64(start), end: int64(end)}
	for i := range n {
		row := []byte(rep("A", lead[i]))
		for k := lead[i]; k < back[i]; k++ {
			kind := byte('T') // three of four are timeouts
			if rnd.IntN(4) == 0 {
				kind = 'U'
			}
			row = append(row, kind)
			// The bed sends a tick's requests at one instant, in the targets' order: a send
			// refused at the end's own instant and known before the answer that ends the
			// outage is booked while the outage is still open.
			atEnd := k == end && i < closer && kind == 'U'
			if k < end && kind == 'T' {
				o.timeouts++
			} else if k < end || atEnd {
				o.refused++
			}
		}
		o.rows[i] = string(row) + rep("A", length-len(row))
	}
	return o
}
