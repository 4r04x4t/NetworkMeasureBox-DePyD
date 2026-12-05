package outage

import (
	"testing"
	"time"
)

// An outage carried over a restart counts the losses sent from the one that carries it on:
// target 1's refused send of 50.0 s (target 0's timeout of the same round was sent before it
// and only showed that target 0 is still lost).
func TestRestartCountsFromTheCarryOn(t *testing.T) {
	b := openBed(t)
	b.restart(30 * time.Second)
	b.play("T"+rep("U", 19)+"A", rep("U", 21)) // the answer is sent at 60 s
	b.want("C")
	wantRow(t, "closed", b.events[0].ev.Row, Row{StartTS: at(0), EndTS: at(60_000), DurationMs: 60_000, DurationSrc: SrcBoot,
		Cause: CauseAllLost, LostUnsendable: 80 + 39, Resumed: true})
	// the 10 s of loss in this run are the outage's line episode, not one more
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: 1}) {
		t.Fatalf("counts %+v", c)
	}
}

// An outage of the run before that is not carried on (the line answers first) leaves nothing
// behind: a loss of the line afterwards is an episode like any other.
func TestRestartNotCarriedOnLeavesTheEpisodesAlone(t *testing.T) {
	b := openBed(t)
	b.restart(30 * time.Second)
	b.play("AATTTAAAA", "AATTTAAAA")
	b.idle(echoTimeout)
	b.want("C")
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMicro: 1, TargetMicro: 2}) {
		t.Fatalf("counts %+v", c)
	}
}

// An outage that ends because the probe stopped observing is one line macro episode; the
// loss after the hole is an episode of its own (6 s here: macro), not part of the outage.
func TestEpisodeAfterAStoppedOutage(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 40) + "...." + rep("U", 13) + rep("A", 4))
	b.want("OC")
	if row := b.events[1].ev.Row; row.End != EndProbeStopped || row.LostUnsendable != 40 {
		t.Fatalf("row %+v", row)
	}
	if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 2, TargetMacro: 2, Gaps: 1}) {
		t.Fatalf("counts %+v", c)
	}
}
