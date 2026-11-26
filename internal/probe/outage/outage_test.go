package outage

import (
	"testing"
	"time"

	"nmb/internal/probe/result"
)

const (
	half = 500 * time.Millisecond
	thr  = 15 * time.Second
)

// T-M02-01 (M02A-R5, REQ-RM-1424, M02-R1): four public targets lost for the threshold are one
// outage that starts at the first loss; lost for less they are none.
func TestThreshold(t *testing.T) {
	b := newBed(t, half, thr, Public, Public, Public, Public)
	lost := rep("T", 40)
	b.play(lost, lost, lost, lost)
	b.want("O")
	open := b.events[0]
	// the loss sent at 15.0 s is known at 16.5 s
	if open.at != 16500*time.Millisecond || rel(open.ev.Row.StartTS) != 0 || open.ev.Row.Cause != CauseAllLost ||
		open.ev.Row.LostTimeout != 4*31 || open.ev.Row.LostUnsendable != 0 || open.ev.Row.EndTS != 0 {
		t.Fatalf("open %+v", open)
	}
	if c := b.d.Counts(); c.Outages != 1 || b.d.LineState(b.clk.Mono()) != LineDown {
		t.Fatalf("counts %+v state %s", c, b.d.LineState(b.clk.Mono()))
	}

	b = newBed(t, half, thr, Public, Public, Public, Public)
	short := rep("T", 30) + rep("A", 10) // the last loss 14.5 s after the first
	b.play(short, short, short, short)
	b.want("")
	if c := b.d.Counts(); c.Outages != 0 || c.LineMacro != 1 || c.TargetMacro != 4 {
		t.Fatalf("counts %+v", c)
	}
}

// M02-R1: the time alone is not enough, three lost probes are needed.
func TestThreeProbes(t *testing.T) {
	b := newBed(t, 20*time.Second, thr, Public)
	b.play("UU")
	b.want("") // 20 s apart, two probes
	b.play("U")
	b.want("O")
}

// T-M02-03 (M02A-R2, KF-0025, REQ-CL-0223, REQ-RM-1144): requests the network refused to send
// are lost and open an outage, and the row says that nothing left the box.
func TestUnsendableOpens(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	row := rep("U", 31)
	b.play(row, row)
	b.want("O")
	open := b.events[0]
	if open.at != 15*time.Second || rel(open.ev.Row.StartTS) != 0 || open.ev.Row.LostUnsendable != 62 || open.ev.Row.LostTimeout != 0 {
		t.Fatalf("open %+v", open)
	}
}

// T-M02-02, T-M02-04 (M02A-R6, R7, KF-0026, REQ-RM-1145, REQ-CL-0224): the gateway answering
// neither hides nor ends an internet outage; one public answer ends it at its send time.
func TestGatewayNeverEndsOrHides(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public, Public)
	b.play(rep("A", 60), rep("T", 60), rep("T", 60))
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseGatewayAnswers || rel(row.StartTS) != 0 {
		t.Fatalf("open %+v", row)
	}
	b.play(rep("A", 20), rep("T", 20), rep("T", 20)) // the gateway goes on answering
	b.want("O")
	b.play("A", "T", "A") // sent at 40.0 s
	b.want("O")           // the row waits for the requests sent before the end (M-02a-fix1)
	b.idle(echoTimeout)
	b.want("OC")
	row := b.events[1].ev.Row
	if rel(row.StartTS) != 0 || row.DurationMs != 40_000 || row.EndTS != row.StartTS+40_000 || row.DurationSrc != SrcMono ||
		row.End != "" || row.ClockStep || row.Resumed {
		t.Fatalf("close %+v", row)
	}

	// everything lost, the gateway too
	b = newBed(t, half, thr, Gateway, Public)
	b.play(rep("T", 40), rep("T", 40))
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseAllLost {
		t.Fatalf("open %+v", row)
	}
	// a gateway that was never measured says nothing
	b = newBed(t, half, thr, Gateway, Public)
	b.play(rep("N", 40), rep("T", 40))
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseAllLost {
		t.Fatalf("open %+v", row)
	}
}

// T-M02-05, T-M02-23 (M02A-R4, R12, REQ-CL-0131, KF-0105): the gateway lost alone is no outage
// and no line episode.
func TestGatewayAloneIsNothing(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public)
	b.play(rep("T", 60)+"A", rep("A", 61))
	b.idle(echoTimeout) // an episode is counted when every request sent before its end is known
	b.want("")
	if c := b.d.Counts(); c.LineMicro+c.LineMacro != 0 || c.TargetMacro != 1 {
		t.Fatalf("counts %+v", c)
	}
}

// T-M02-09 (M02A-R4, M02-R8): without a public target the others decide; without any target
// there is no detector.
func TestDecidingSet(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Gateway)
	b.play(rep("T", 40), rep("T", 40))
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseAllLost {
		t.Fatalf("open %+v", row)
	}
	for _, cfg := range []Config{{}, {Roles: []Role{Public}}, {Roles: []Role{Public}, Threshold: thr},
		{Roles: make([]Role, MaxTargets+1), Threshold: thr, MaxGap: time.Second}} {
		if New(cfg) != nil {
			t.Errorf("a detector for %+v", cfg)
		}
	}
}

// T-M02-11 (M02A-R6, REQ-RE-0071, M02-F1): the start is the latest first loss of the deciding
// targets, the end the answer's send time, to the millisecond, whenever they became known.
func TestStartAndEndToTheMs(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.clk.Advance(123 * time.Millisecond)
	b.play("AA"+rep("T", 60)+"AA", "AAAAA"+rep("U", 50)+"AAAAAAAAA")
	b.want("OC")
	row := b.events[1].ev.Row
	// the second target's first loss is at tick 5, its first answer after at tick 55
	if rel(row.StartTS) != 123+2500 || row.DurationMs != 25_000 || rel(row.EndTS) != 123+27_500 {
		t.Fatalf("row %+v", row)
	}
	if row.LostTimeout == 0 || row.LostUnsendable != 50 {
		t.Fatalf("row %+v", row)
	}
}

// T-M02-06 (M02A-R9, KF-0222, KF-0361): outcomes that become known out of send order.
func TestOutOfOrder(t *testing.T) {
	b := newBed(t, half, time.Second, Public)
	at := func(ms int, o result.Outcome) result.Result {
		return result.Result{Outcome: o, TxMono: b.origin.Add(time.Duration(ms) * time.Millisecond), TxWallMs: bedStart.UnixMilli() + int64(ms)}
	}
	// the answer sent at 1.0 s is known before the timeout of the request sent at 0.5 s: that
	// loss joins no run
	for _, r := range []result.Result{at(0, result.Answered), at(1000, result.Answered), at(500, result.LostTimeout),
		at(1500, result.LostUnsendable), at(2000, result.LostUnsendable), at(2500, result.LostUnsendable)} {
		b.feed(r)
	}
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 1500 || row.LostUnsendable != 3 || row.LostTimeout != 0 {
		t.Fatalf("open %+v", row)
	}
	// an answer sent before the outage began ends nothing; an older answer than the latest is ignored
	b.feed(at(1200, result.Answered))
	b.feed(at(700, result.Answered))
	b.want("O")
	b.feed(at(3000, result.Answered))
	b.want("OC")
	if row := b.events[1].ev.Row; row.DurationMs != 1500 {
		t.Fatalf("close %+v", row)
	}
	// a loss known after the answer that followed it opens nothing
	b.feed(at(2800, result.LostTimeout))
	b.want("OC")
	// a result of a target that does not exist, or without a send time, is ignored
	b.feed(result.Result{Target: 7, Outcome: result.LostTimeout, TxMono: b.origin})
	b.feed(result.Result{Outcome: result.LostTimeout})
	b.want("OC")
}

// An answer sent inside a run that also holds later losses ends all of the run (brief D2): the
// outage is never claimed earlier than proven.
func TestAnswerInsideRun(t *testing.T) {
	b := newBed(t, half, time.Second, Public)
	at := func(ms int, o result.Outcome) result.Result {
		return result.Result{Outcome: o, TxMono: b.origin.Add(time.Duration(ms) * time.Millisecond), TxWallMs: bedStart.UnixMilli() + int64(ms)}
	}
	for _, r := range []result.Result{at(0, result.LostUnsendable), at(1000, result.LostUnsendable), at(500, result.Answered),
		at(1500, result.LostUnsendable)} {
		b.feed(r)
	}
	b.want("") // without the answer: three probes over 1.5 s
}

// T-M02-12 (M02A-R3, REQ-TS-0075, KF-0152): requests that were not measured open nothing, end
// a run, and neither close an open outage nor keep one from being seen.
func TestNotMeasured(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("N", 80), rep("N", 80))
	b.want("")
	if got := b.d.LineState(b.clk.Mono()); got != LineUnknown {
		t.Fatalf("line %s", got)
	}
	// 10 s lost, one request not measured, 10 s lost: no run reaches the threshold
	b = newBed(t, half, thr, Public, Public)
	row := rep("U", 20) + "N" + rep("U", 20)
	b.play(row, row)
	b.want("")
	// an open outage stays open through a few requests that were not measured, and counts them
	b = newBed(t, half, thr, Public, Public)
	row = rep("U", 31) + "NNN" + rep("U", 5)
	b.play(row, row)
	b.want("O")
	if cur, open := b.d.Open(); !open || cur.NotMeasured != 6 {
		t.Fatalf("open %v %+v", open, cur)
	}
	// a target that is never measured (a family without a socket) is left out of the decision
	b = newBed(t, half, thr, Public, Public)
	b.play(rep("N", 40), rep("U", 40))
	b.want("O")
}

// M02A-R10 (M-02 3.10, KF-0253): time without results is no evidence; the run starts again.
func TestGap(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 20)) // 10 s
	b.idle(20 * time.Second)
	b.play(rep("U", 30)) // 14.5 s after the stall
	b.want("")
	if c := b.d.Counts(); c.Gaps != 1 {
		t.Fatalf("counts %+v", c)
	}
	b.play("U")
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 30_000 {
		t.Fatalf("open %+v", row)
	}
}

// T-M02-13 (M02A-R11, KF-0052, REQ-TS-0281): a wall clock that steps during an outage changes
// nothing of the row but its flag.
func TestClockStep(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 40))
	b.clk.StepWall(3 * time.Hour)
	b.play(rep("U", 20) + "A")
	b.want("OC")
	row := b.events[1].ev.Row
	if rel(row.StartTS) != 0 || row.DurationMs != 30_000 || rel(row.EndTS) != 30_000 || row.DurationSrc != SrcMono || !row.ClockStep {
		t.Fatalf("row %+v", row)
	}
	// backwards, during the run that opens it
	b = newBed(t, half, thr, Public)
	b.play(rep("U", 10))
	b.clk.StepWall(-time.Hour)
	b.play(rep("U", 30) + "A")
	b.want("OC")
	if row := b.events[1].ev.Row; rel(row.StartTS) != 0 || row.DurationMs != 20_000 || !row.ClockStep {
		t.Fatalf("row %+v", row)
	}
}

// T-M02-07, -20, -22 (M02A-R12, REQ-RM-0111, REQ-RE-0141, REQ-TS-0101): micro and macro
// episodes of a target and of the line.
func TestEpisodes(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	// 3 s of total loss: one line micro episode, no outage (7 probes, 3.0 s from first to last)
	row := "A" + rep("U", 7) + "A"
	b.play(row, row)
	b.want("")
	if c := b.d.Counts(); c != (Counts{LineMicro: 1, TargetMicro: 2}) {
		t.Fatalf("counts %+v", c)
	}
	// 4.5 s is micro, 5.0 s is macro
	b.play(rep("U", 10)+"A", rep("U", 10)+"A")
	b.play(rep("U", 11)+"A", rep("U", 11)+"A")
	if c := b.d.Counts(); c != (Counts{LineMicro: 2, LineMacro: 1, TargetMicro: 4, TargetMacro: 2}) {
		t.Fatalf("counts %+v", c)
	}
	// one target alone: a target episode, no line episode; and a single lost probe
	b.play(rep("U", 11)+"A", rep("A", 12))
	b.play("ATAAAA", "AAAAAA")
	if c := b.d.Counts(); c != (Counts{LineMicro: 2, LineMacro: 1, TargetMicro: 5, TargetMacro: 3}) {
		t.Fatalf("counts %+v", c)
	}
	// the line episode is the time in which both are lost: 2 s here, though each run is 6 s
	b.play(rep("U", 13)+rep("A", 9), rep("A", 8)+rep("U", 13)+"A")
	if c := b.d.Counts(); c != (Counts{LineMicro: 3, LineMacro: 1, TargetMicro: 5, TargetMacro: 5}) {
		t.Fatalf("counts %+v", c)
	}
}

// T-M02-08 (REQ-TS-0281): a line that answers once every 10 s for 10 minutes has no outage;
// its loss shows as macro episodes.
func TestFlapping(t *testing.T) {
	b := newBed(t, half, thr, Public, Public)
	row := rep(rep("T", 20)+"A", 57)
	b.play(row, row)
	b.idle(echoTimeout)
	b.want("")
	if c := b.d.Counts(); c.Outages != 0 || c.LineMacro != 57 || c.LineMicro != 0 {
		t.Fatalf("counts %+v", c)
	}
}

// T-M02-42 (M02A-R10, REQ-TS-0258): the line state follows the decision and is unknown without
// recent samples.
func TestLineState(t *testing.T) {
	b := newBed(t, half, thr, Public)
	state := func() string { return b.d.LineState(b.clk.Mono()) }
	if state() != LineUnknown {
		t.Fatalf("before any result: %s", state())
	}
	b.play("AAA")
	if state() != LineUp {
		t.Fatalf("answered: %s", state())
	}
	b.play("UUU")
	if state() != LineLosing {
		t.Fatalf("losing: %s", state())
	}
	b.play(rep("U", 30))
	if state() != LineDown {
		t.Fatalf("down: %s", state())
	}
	b.idle(10 * time.Second)
	if state() != LineUnknown {
		t.Fatalf("stalled: %s", state())
	}
	if _, open := b.d.Open(); !open {
		t.Fatal("the stall closed the outage")
	}
	b.play("A")
	if state() != LineUp {
		t.Fatalf("back: %s", state())
	}
	b.want("OC")
}

// T-M02-26 (M02A-R23, REQ-RM-1159, KF-0039): the codes are codes; none is a conclusion.
func TestCodesOnly(t *testing.T) {
	for _, c := range []string{CauseAllLost, CauseGatewayAnswers, SrcMono, SrcBoot, SrcWall, EndProbeStopped, ClockUnsynced,
		LineUp, LineLosing, LineDown, LineUnknown} {
		for _, r := range c {
			if (r < 'a' || r > 'z') && r != '_' {
				t.Errorf("code %q", c)
			}
		}
		for _, word := range []string{"fault", "isp", "lan", "proof", "guilty"} {
			if c == word || len(c) > len(word) && (c[:len(word)+1] == word+"_" || c[len(c)-len(word)-1:] == "_"+word) {
				t.Errorf("code %q names a conclusion", c)
			}
		}
	}
}

// M02A-R22: a result costs no allocation.
func TestFeedAllocatesNothing(t *testing.T) {
	b := newBed(t, half, thr, Public, Public, Public, Public)
	tx := b.clk.Mono()
	n := 0
	avg := testing.AllocsPerRun(2000, func() {
		n++
		tx = tx.Add(half)
		o := result.LostUnsendable
		if n%97 == 0 {
			o = result.Answered
		}
		for i := range 4 {
			b.d.Feed(result.Result{Target: i, Outcome: o, TxMono: tx, TxWallMs: int64(n) * 500})
		}
	})
	if avg != 0 {
		t.Fatalf("%v allocations per round", avg)
	}
	if b.d.Counts().Outages == 0 {
		t.Fatal("the run opened no outage")
	}
}
