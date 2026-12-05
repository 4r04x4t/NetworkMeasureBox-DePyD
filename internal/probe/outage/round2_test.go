package outage

import (
	"math/rand/v2"
	"testing"
	"time"

	"nmb/internal/probe/result"
)

// The findings of the independent check of M-02a (round 2) as tests, and the planted faults it
// found alive.

// F1 (M02A-R3, R5): one target is dead for long, the other answers all the time. A request of
// the answering target that is not measured, or a few of them, opens nothing: an answer at or
// after the would-be start forbids the outage.
func TestNotMeasuredOnAHealthyTargetOpensNothing(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("T", 208), rep("A", 200)+"NAAAAAAA")
	b.want("")
	b = newBed(t, half, thr, Public, Public, Public, Public)
	dead, alive := rep("T", 1212), rep("A", 1200)+rep("N", 6)+rep("A", 6)
	b.play(dead, dead, alive, alive)
	b.want("")
	// a target that answered after the other one's run began and is not measured from then on
	// keeps the outage from opening for as long as that run lasts (a limit, not a claim: when
	// the line went down after that answer is not known); a run that begins after its last
	// answer opens one without it
	b = newBed(t, half, thr, Public, Public)
	b.play(rep("U", 80), rep("A", 9)+rep("N", 71))
	b.want("")
	b.play("A"+rep("U", 31), rep("N", 32))
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 40_500 {
		t.Fatalf("open %+v", row)
	}
}

// F1 (seed 226 of the verifier's property run): a target that was not measured and has just sent
// a request again is not left out while that request is in flight; its answer would end an
// outage of less than the threshold.
func TestUnmeasuredTargetWithARequestInFlight(t *testing.T) {
	b := newBed(t, half, 5*time.Second, Public, Public)
	b.play(rep("U", 9), rep("N", 9))
	slow := result.Result{Target: 1, Outcome: result.Answered, TxMono: b.clk.Mono(), TxWallMs: b.clk.Wall().UnixMilli()}
	b.queue = append(b.queue, queued{due: slow.TxMono.Add(1300 * time.Millisecond), r: slow})
	b.send(0, 'U')
	b.clk.Advance(half)
	b.play("UUUU", "AAAA") // at 5.0 s the first target's run is 5 s long; the answer of 4.5 s comes at 5.8 s
	b.want("")
}

// F1, planted "the not-measured state is not cleared by a loss": a target that was not measured
// once and is lost from then on takes part again; the outage starts at its first loss.
func TestLossAfterNotMeasuredTakesPart(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("U", 50), rep("A", 10)+"N"+rep("U", 39))
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 5500 || row.LostUnsendable != 42+31 {
		t.Fatalf("open %+v", row)
	}
}

// F2 (M02A-R5): timeouts from 0 to 14.0 s, the request of 14.5 s answered after 1.2 s, a refused
// send at 15.0 s. The 15 s are not proven while the request of 14.5 s is in flight, and its
// answer ends the run: no outage.
func TestRequestInFlightProvesNothing(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("T", 29))
	slow := result.Result{Outcome: result.Answered, TxMono: b.clk.Mono(), TxWallMs: b.clk.Wall().UnixMilli()}
	b.queue = append(b.queue, queued{due: slow.TxMono.Add(1200 * time.Millisecond), r: slow})
	b.clk.Advance(half)
	b.play("UAAAA")
	b.want("")
	// the same with the slow request lost: the outage opens once that is known, from the start
	b = newBed(t, half, thr, Public)
	b.play(rep("T", 30) + "UUUU")
	b.want("O")
	if open := b.events[0]; open.at != 16*time.Second || rel(open.ev.Row.StartTS) != 0 {
		t.Fatalf("open %+v", open)
	}
}

// F3 (M02A-R10): time the probe did not observe inside an open outage is no outage time. After
// a stall, or a stretch in which nothing was measured, the outage ends at its last proven loss;
// losses after it are a new run.
func TestUnobservedTimeEndsAnOpenOutage(t *testing.T) {
	stopped := Row{StartTS: at(0), EndTS: at(19_500), DurationMs: 19_500, DurationSrc: SrcMono, Cause: CauseAllLost, LostUnsendable: 40,
		End: EndProbeStopped}
	for name, after := range map[string]func(b *bed){
		"a stall, then an answer":          func(b *bed) { b.idle(time.Hour); b.play("A") },
		"a stall, then losses":             func(b *bed) { b.idle(time.Hour); b.play("UUA") },
		"an hour not measured, an answer":  func(b *bed) { b.play(rep("N", 7200) + "A") },
		"five requests not measured, loss": func(b *bed) { b.play("NNNNNUU") },
	} {
		b := newBed(t, half, thr, Public)
		b.play(rep("U", 40))
		after(b)
		b.want("OC")
		row := b.events[1].ev.Row
		row.NotMeasured = 0
		wantRow(t, name, row, stopped)
		if _, open := b.d.Open(); open {
			t.Fatalf("%s: still open", name)
		}
	}
	// the line is still down after the stall: a new outage, from the first loss after it
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 40))
	b.idle(time.Hour)
	b.play(rep("U", 31))
	b.want("OCO")
	if row := b.events[2].ev.Row; rel(row.StartTS) != 20_000+3_600_000 {
		t.Fatalf("the new outage %+v", row)
	}
}

// propRun: random streams of up to four targets (up, down, flaky, not measured), answers known
// after a random round trip below the timeout. It returns the rows and every answered request.
func propRun(t *testing.T, seed uint64) (rows []Row, answered []int64) {
	rnd := rand.New(rand.NewPCG(seed, 99)) // #nosec G404 -- a fixed-seed script, the same every run
	n := 1 + rnd.IntN(4)
	b := newBed(t, half, 5*time.Second, make([]Role, n)...)
	state := make([]int, n)
	for range 1500 {
		b.deliver()
		for i := range n {
			if rnd.IntN(40) == 0 {
				state[i] = rnd.IntN(4)
			}
			letter := "A" + string("TTU"[rnd.IntN(3)]) + string("AT"[rnd.IntN(2)]) + "N"
			if letter[state[i]] != 'A' {
				b.send(i, letter[state[i]])
				continue
			}
			r := result.Result{Target: i, Outcome: result.Answered, TxMono: b.clk.Mono(), TxWallMs: b.clk.Wall().UnixMilli()}
			b.queue = append(b.queue, queued{due: r.TxMono.Add(time.Duration(rnd.IntN(1400)) * time.Millisecond), r: r})
			answered = append(answered, r.TxWallMs)
		}
		b.clk.Advance(b.interval)
	}
	b.deliver()
	for _, e := range b.events {
		if e.ev.Kind == Closed {
			rows = append(rows, e.ev.Row)
		}
	}
	return rows, answered
}

// F1, F2 (the verifier's property): over 120 random streams with requests that are not
// measured, no row is shorter than the threshold, and no row holds an answered request sent
// after its start and more than the echo timeout before its end (the end itself can lie up to
// one timeout after an answer that was known later: brief D2).
func TestNoRowHoldsAnAnswer(t *testing.T) {
	total := 0
	for seed := uint64(1); seed <= 120; seed++ {
		rows, answered := propRun(t, seed)
		total += len(rows)
		for _, row := range rows {
			checkRowHoldsNoAnswer(t, seed, row, answered)
		}
	}
	if total < 100 {
		t.Fatalf("the streams made only %d outages", total)
	}
}

func checkRowHoldsNoAnswer(t *testing.T, seed uint64, row Row, answered []int64) {
	t.Helper()
	if row.DurationMs < 5000 {
		t.Fatalf("seed %d: a row shorter than the threshold: %+v", seed, row)
	}
	for _, ms := range answered {
		if ms > row.StartTS && ms < row.EndTS-echoTimeout.Milliseconds() {
			t.Fatalf("seed %d: outage %d..%d ms holds a request answered at %d ms", seed, rel(row.StartTS), rel(row.EndTS), rel(ms))
		}
	}
}

// sentAt is a result of the first target by its send time in ms after the bed's start.
type sentAt struct {
	ms int64
	o  result.Outcome
}

// feedAt feeds the results of the first target in the order given, which is the order their
// outcomes are known in. A request that is fed later but was sent no later than one fed
// already is in flight meanwhile (the bed's queue says so, as the engine would).
func (b *bed) feedAt(seq ...sentAt) {
	var latest int64
	for k, r := range seq {
		latest = max(latest, r.ms)
		b.queue = b.queue[:0]
		for _, later := range seq[k+1:] {
			if later.ms <= latest {
				b.queue = append(b.queue, queued{r: result.Result{TxMono: b.origin.Add(time.Duration(later.ms) * time.Millisecond)}})
			}
		}
		b.feed(result.Result{Outcome: r.o, TxMono: b.origin.Add(time.Duration(r.ms) * time.Millisecond), TxWallMs: at(r.ms)})
	}
}

// F9, planted faults of the order rules (M02A-R9), each with a stream that tells it.
func TestOrderRulesPlants(t *testing.T) {
	const A, T, U = result.Answered, result.LostTimeout, result.LostUnsendable
	// "an older answer is not ignored": the answer of 800 ms known after the one of 1000 ms must
	// not make the late loss of 900 ms a loss after the latest answer
	b := newBed(t, half, time.Second, Public)
	b.feedAt([]sentAt{{1000, A}, {800, A}, {900, T}, {1500, U}, {2000, U}, {2500, U}}...)
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 1500 {
		t.Fatalf("older answer: open %+v", row)
	}
	// "any answer ends the run": an answer sent before the run began, known late, ends nothing
	b = newBed(t, half, time.Second, Public)
	b.feedAt([]sentAt{{1000, A}, {1500, U}, {2000, U}, {1200, A}, {2500, U}}...)
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 1500 {
		t.Fatalf("answer before the run: open %+v", row)
	}
	// "the latest send time moves backwards": a timeout known late must not make the next
	// result look like one after a gap
	b = newBed(t, half, 2*time.Second, Public)
	b.feedAt([]sentAt{{2000, U}, {2500, U}, {3000, U}, {1600, T}, {3500, U}, {4000, U}}...)
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 1600 || b.d.Counts().Gaps != 0 {
		t.Fatalf("late timeout: open %+v, gaps %d", row, b.d.Counts().Gaps)
	}
}

// M02A-R10: a hole is more than the gap bound between two requests, not between two results.
// Requests that bridge the distance between two results are no hole, whenever their outcomes
// come (an interval shorter than a third of the timeout); the same distance with nothing sent
// between is one, also when the first request after it is known last.
func TestGapIsBetweenSends(t *testing.T) {
	const T, U = result.LostTimeout, result.LostUnsendable
	for _, c := range []struct {
		seq  []sentAt
		gaps uint64
	}{
		{[]sentAt{{0, U}, {1400, U}, {500, T}, {1000, T}}, 0},
		{[]sentAt{{0, U}, {1400, U}}, 1},
		{[]sentAt{{0, U}, {1400, U}, {200, T}}, 1},
		{[]sentAt{{0, U}, {1400, U}, {1200, T}}, 1},
	} {
		b := newBed(t, 200*time.Millisecond, time.Second, Public)
		b.feedAt(c.seq...)
		if gaps := b.d.Counts().Gaps; gaps != c.gaps {
			t.Fatalf("%v: %d gaps, want %d", c.seq, gaps, c.gaps)
		}
	}
}

// R2-4: the last loss of an open outage, for the state file and for a row that ends because
// the probe stopped observing. A loss that is known while an older request of the target is
// in flight is not the outage's yet (that request may still be answered, which would end the
// outage before it): the state entry ends at the last loss with nothing older in flight.
func TestLastProvenLossOfAnOpenOutage(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 40) + "TU") // the timeout of 20.0 s is in flight when the refused send of 20.5 s is known
	e, open := b.d.Entry()
	// (nor is that refused send counted yet: it waits for the request sent before it)
	if !open || e.LastTS != at(19_500) || e.LostUnsendable != 40 {
		t.Fatalf("entry with a request in flight: %+v", e)
	}
	// rounds not measured from 21.0 s on. The timeout of 20.0 s is known at 21.5 s; with it the
	// refused send of 20.5 s is the outage's last loss. The target is unmeasured from 21.0 s:
	// the stretch without a measurement is over the bound at 23.0 s
	b.play("NNNNNN")
	b.want("OC")
	wantRow(t, "stopped", b.events[1].ev.Row, Row{StartTS: at(0), EndTS: at(20_500), DurationMs: 20_500, DurationSrc: SrcMono,
		Cause: CauseAllLost, LostUnsendable: 41, LostTimeout: 1, NotMeasured: 5, End: EndProbeStopped})
	if b.d.Counts().Gaps != 1 {
		t.Fatalf("the stop is not counted: %+v", b.d.Counts())
	}
}

// R2-4 (F6 at the detector): a state entry that proves less than the threshold is no entry:
// no event, and it is counted as refused; one of exactly the threshold is taken.
func TestRestartRefusesAShortEntry(t *testing.T) {
	b := newBed(t, half, thr, Public)
	boot, _ := b.clk.Boot()
	short := Entry{StartTS: at(0), LastTS: at(14_999), Boot: boot.Boot, StartBootMs: boot.Ms - 15_000, LastBootMs: boot.Ms - 1,
		Cause: CauseAllLost, LostUnsendable: 30}
	if ev, ok, extra := b.d.Resume(State{Outages: []Entry{short}}); ok || extra != 1 {
		t.Fatalf("a short entry gave %+v, %d refused", ev, extra)
	}
	if _, open := b.d.Open(); open {
		t.Fatal("an outage is open")
	}
	short.StartBootMs--
	if ev, ok, extra := b.d.Resume(State{Outages: []Entry{short}}); !ok || extra != 0 || ev.Kind != Resumed {
		t.Fatalf("an entry of the threshold's length gave %+v, %v, %d", ev, ok, extra)
	}
}
