package outage

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/result"
)

// Round 3 of package M-02a-fix1 (the recheck of 506c6f7): the row and the line's episodes
// around a request that was not measured, and what happens when the window does not hold
// what waits.

// windowBed is a bed whose detector has the given window.
func windowBed(t *testing.T, interval time.Duration, window int, roles ...Role) *bed {
	t.Helper()
	b := newBed(t, interval, thr, roles...)
	boot, ok := b.clk.Boot()
	b.d = New(Config{Roles: roles, Threshold: thr, MaxGap: 3 * interval, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: ok,
		InFlight: b.inFlight, Window: window})
	return b
}

// R2-1: a request that was not measured, fed before the timeouts around it are known, does
// not cut the outage (its start lies before it), so it must not cut the row or make a line
// episode beside the outage: every timeout sent from the row's start to before its end is in
// the row, wherever the order of a tick puts the start, and the line has the outage's one
// macro episode (a line episode that ends at the unmeasured request touches the outage).
func TestNotMeasuredInsideAnOutage(t *testing.T) {
	for _, c := range []struct {
		row    string
		counts Counts
	}{
		// 1.0 s after the first loss
		{"AAAA" + "TT" + "N" + rep("T", 40) + rep("A", 6), Counts{Outages: 1, LineMacro: 1, TargetMicro: 1, TargetMacro: 1}},
		// 2.0 s after it: the timeouts known before it are a run that it ends
		{"AAAA" + "TTTT" + "N" + rep("T", 40) + rep("A", 6), Counts{Outages: 1, LineMacro: 1, TargetMicro: 1, TargetMacro: 1}},
		// in the middle of 30 s of loss: the outage is the part after it
		{"AAAA" + rep("T", 20) + "N" + rep("T", 40) + rep("A", 6), Counts{Outages: 1, LineMacro: 1, TargetMacro: 2}},
	} {
		for order := range orders {
			b := newBed(t, half, thr, Public)
			b.playIn(order, c.row)
			b.idle(echoTimeout)
			b.want("OC")
			row := b.events[1].ev.Row
			sent := int64(strings.Count(c.row[rel(row.StartTS)/500:rel(row.EndTS)/500], "T"))
			if row.LostTimeout != sent || sent < 40 || row.End != "" {
				t.Errorf("%q order %d: row %+v, %d timeouts were sent in it", c.row, order, row, sent)
			}
			if got := b.d.Counts(); got != c.counts {
				t.Errorf("%q order %d: counts %+v, want %+v", c.row, order, got, c.counts)
			}
		}
	}
}

// A target that is not measured when the outage opens brings its losses sent from the start
// on, though unmeasured requests cut its runs since: target 0 is lost from 0 s, target 1 from
// 2.0 s (the start); target 0 has unmeasured requests at 8.0, 14.0, 17.0 and 17.5 s, the third
// in the round in which target 1's 15 s are proven and the outage opens.
func TestUnmeasuredTargetBringsItsLossesFromTheStart(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("U", 16)+"N"+rep("U", 11)+"N"+rep("U", 5)+"NN"+rep("U", 9)+rep("A", 5),
		rep("A", 4)+rep("U", 41)+rep("A", 5))
	b.want("OC")
	open, row := b.events[0], b.events[1].ev.Row
	if rel(open.ev.Row.StartTS) != 2000 || rel(row.EndTS) != 22_500 {
		t.Fatalf("open %+v, closed %+v", open, row)
	}
	// target 0 after 2.0 s: 11 + 11 + 5 + 9 (its send of 2.0 s itself goes before target 1's of
	// the same round, which is the start); target 1: 41
	if open.at != 17*time.Second || row.LostUnsendable != 11+11+5+9+41 {
		t.Fatalf("open %+v, row %+v, want it opened at 17 s and %d refused sends", open, row, 11+11+5+9+41)
	}
}

// A target that is not measured during the whole outage brings nothing: its losses of
// before the outage are not the outage's.
func TestUnmeasuredTargetBringsNothingOfBefore(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play("AAUUUAA"+rep("N", 45), rep("A", 7)+rep("U", 40)+rep("A", 5))
	b.want("OC")
	if row := b.events[1].ev.Row; row.LostUnsendable != 40 || rel(row.StartTS) != 3500 {
		t.Fatalf("row %+v, want target 1's 40 refused sends from 3500 ms", row)
	}
}

// A line episode that ended with no answer after it and is followed by no outage is counted
// once a deciding target answers; one that lies before an outage that opens later is counted
// then, and one that the outage starts in is not.
func TestLineEpisodeEndedByAnUnmeasuredRequest(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public)
	b.play(rep("A", 9), "AA"+"UUU"+"NNNN") // (the gateway's answers say nothing of the line)
	if c := b.d.Counts(); c != (Counts{TargetMicro: 1}) {
		t.Fatalf("while no deciding target has answered since: counts %+v", c)
	}
	b.play("A", "A")
	if c := b.d.Counts(); c != (Counts{TargetMicro: 1, LineMicro: 1}) {
		t.Fatalf("after the answer: counts %+v", c)
	}
	// 1.5 s of loss, unmeasured for 5 s (a hole for the decision), then an outage of its own
	b = newBed(t, half, thr, Public)
	b.play("AA" + "UUU" + rep("N", 10) + rep("U", 40) + "A")
	b.want("OC")
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, LineMicro: 1, TargetMicro: 1, TargetMacro: 1}) || rel(b.events[1].ev.Row.StartTS) != 7500 {
		t.Fatalf("an episode before the outage: counts %+v, row %+v", c, b.events[1].ev.Row)
	}
}

// A target that answers again after an unmeasured request is measured again: the line has no
// episode while it answers.
func TestAnswerEndsUnmeasured(t *testing.T) {
	for order := range orders {
		b := newBed(t, half, thr, Public, Public)
		b.playIn(order, "NAAAAAAAA", "AATTTAAAA")
		b.idle(echoTimeout)
		if c := b.d.Counts(); c != (Counts{TargetMicro: 1}) {
			t.Errorf("order %d: counts %+v, want one episode of target 1 and none of the line", order, c)
		}
	}
}

// The requests of one round are sent one after the other; the bed sends them at one instant,
// in the targets' order. A refused send of target 1 waits for target 0's request of the same
// instant, which is in flight: it is not in the row before that one is.
func TestSameInstantWaitsForTheRequestInFlight(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("U", 40), rep("U", 40))
	b.deliver()
	b.send(0, 'T') // 20.0 s
	b.send(1, 'U')
	if row, _ := b.d.Open(); row.LostUnsendable != 80 || row.LostTimeout != 0 {
		t.Fatalf("with target 0's request in flight: %+v", row)
	}
	b.idle(echoTimeout)
	if row, _ := b.d.Open(); row.LostUnsendable != 81 || row.LostTimeout != 1 {
		t.Fatalf("after its timeout: %+v", row)
	}
}

// R2-2: the daemon's window (echo timeout / interval + 3) holds what waits in every order,
// also with answers that take up to 1.4 s; without the 3 it does not. Counts.Unordered says so.
func TestWindowHoldsWhatWaits(t *testing.T) {
	for _, interval := range []time.Duration{half, half / 2} {
		fits := int(echoTimeout/interval) + 3
		for order := range orders {
			windowFits(t, interval, order, fits)
		}
		// target 0's request is in flight for the whole timeout; meanwhile target 1 answers and
		// target 0 is refused in every round, and the round of the timeout is known before it
		b := windowBed(t, interval, int(echoTimeout/interval), Public, Public)
		b.playIn(orderAnswerThenExpiry, "AAT"+rep("U", 8)+"AAAA", rep("A", 15))
		b.idle(echoTimeout)
		if c := b.d.Counts(); c.Unordered == 0 {
			t.Fatalf("interval %v: a window without the spare held everything: %+v", interval, c)
		}
	}
}

// windowFits: no stream of 6 rounds over answers, late answers, timeouts and refused sends,
// beside a second target, leaves a result out of order with the window given.
func windowFits(t *testing.T, interval time.Duration, order, window int) {
	t.Helper()
	eachScript("ATUL", 6, func(s string) {
		b := windowBed(t, interval, window, Public, Public)
		b.playIn(order, "AA"+s+rep("A", 4), "TU"+s+rep("L", 4))
		b.idle(echoTimeout)
		if c := b.d.Counts(); c.Unordered != 0 {
			t.Fatalf("interval %v order %d %q: %d results out of order with a window of %d", interval, order, s, c.Unordered, window)
		}
	})
}

// R2-2: results that come too late for the order are counted where they still can be, and no
// loss twice. With a window of 1 the answers after a timeout are counted before it.
func TestStaleResults(t *testing.T) {
	// a timeout whose answer was pushed out before it: one micro episode of its own; three
	// timeouts, the last known after the answer that ended the run was counted: that episode's
	b := windowBed(t, half, 1, Public)
	b.play("AATAAAAAATTTAAAAAA")
	b.idle(echoTimeout)
	if c := b.d.Counts(); c.TargetMicro != 2 || c.TargetMacro != 0 || c.Unordered == 0 {
		t.Fatalf("window 1: counts %+v, want the two episodes of the script", c)
	}
	// by hand, against a detector that is told of nothing in flight: a loss sent before the
	// latest applied result joins the open episode; an answer sent before it changes nothing
	b = newBed(t, half, thr, Public)
	boot, _ := b.clk.Boot()
	b.d = New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: true})
	b.feedAt(sentAt{0, result.Answered}, sentAt{1000, result.LostUnsendable}, sentAt{1500, result.LostUnsendable},
		sentAt{1200, result.LostTimeout}, sentAt{1300, result.Answered}, sentAt{2000, result.Answered})
	if c := b.d.Counts(); c != (Counts{LineMicro: 1, TargetMicro: 1, Unordered: 2}) {
		t.Fatalf("stale loss and answer: counts %+v, want one episode", c)
	}
	// a stale loss sent inside the counted episode's span (it ended at 2.0 s) is that episode's
	b.feedAt(sentAt{1700, result.LostTimeout})
	if c := b.d.Counts(); c.TargetMicro != 1 || c.Unordered != 3 {
		t.Fatalf("a stale loss of the counted episode: counts %+v", c)
	}
	// two stale losses with no episode to join are one micro episode, not two
	b.feedAt(sentAt{3000, result.Answered}, sentAt{2500, result.LostTimeout}, sentAt{2600, result.LostTimeout})
	if c := b.d.Counts(); c.TargetMicro != 2 || c.Unordered != 5 {
		t.Fatalf("two stale losses: counts %+v, want one more episode", c)
	}
}

// scriptLine is a line of 1 to 3 targets over 150 rounds that is up, down or flaky for
// stretches, with one request in 30 not measured.
func scriptLine(seed uint64) []string {
	rnd := rand.New(rand.NewPCG(seed, 11)) // #nosec G404 -- a fixed-seed script, the same every run
	rows := make([][]byte, 1+rnd.IntN(3))
	state, left := 0, 0
	for k := 0; k < 150; k++ {
		if left == 0 {
			state, left = rnd.IntN(3), 1+rnd.IntN(60)
		}
		left--
		for i := range rows {
			c := "A" + "TTTU" + "ATTUA"
			letter := c[[]int{0, 1, 5}[state]+rnd.IntN([]int{1, 4, 5}[state])]
			if rnd.IntN(30) == 0 {
				letter = 'N'
			}
			rows[i] = append(rows[i], letter)
		}
	}
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = string(rows[i]) + rep("A", 6)
	}
	return out
}

// sentInside is the losses the rows hold after the round of the row's start and before the
// round of its end, of each target up to its own first answer in that time.
func sentInside(rows []string, row Row) (lost int64) {
	for _, r := range rows {
		for k := rel(row.StartTS)/500 + 1; k < rel(row.EndTS)/500 && r[k] != 'A'; k++ {
			if r[k] == 'T' || r[k] == 'U' {
				lost++
			}
		}
	}
	return lost
}

// shortRows counts the bed's rows that an answer ended, and those of them that hold fewer
// losses than the script sent inside them.
func shortRows(t *testing.T, b *bed, script []string) (rows, short int) {
	t.Helper()
	for _, e := range b.events {
		row := e.ev.Row
		if e.ev.Kind != Closed || row.End != "" {
			continue
		}
		rows++
		if got, sent := row.LostTimeout+row.LostUnsendable, sentInside(script, row); got < sent {
			short++
			t.Errorf("row %d to %d ms holds %d losses, %d were sent inside it: %q", rel(row.StartTS), rel(row.EndTS), got, sent, script)
		}
	}
	return rows, short
}

// R2-1 over 1,500 random lines with unmeasured requests, in every order: no row that an answer
// ended holds fewer losses than were sent inside its own span.
func TestRowHoldsWhatWasSentInsideIt(t *testing.T) {
	rows, short := 0, 0
	for seed := uint64(1); seed <= 1500; seed++ {
		script := scriptLine(seed)
		b := newBed(t, half, thr, make([]Role, len(script))...)
		b.playIn(int(seed%orders), script...)
		b.idle(echoTimeout)
		n, bad := shortRows(t, b, script)
		rows, short = rows+n, short+bad
	}
	if short > 0 || rows < 300 {
		t.Fatalf("%d of %d rows hold fewer losses than were sent inside them", short, rows)
	}
}
