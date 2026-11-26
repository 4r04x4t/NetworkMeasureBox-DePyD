package outage

import (
	"testing"
	"time"

	"nmb/internal/probe/result"
	tbclock "nmb/internal/testbed/clock"
)

// FuzzDetector (M-02 6.2): any stream of results of a gateway and two public targets, in any
// order of send times. At most one outage is open; one opens only on a lost result of a public
// target and closes on an answer of one, or at its last proven loss when the stream shows that
// the probe stopped observing (a gap, a stretch without a measurement); a result of the gateway
// never changes the state and one that was not measured never opens; a row's end is its start
// plus its duration, on the monotonic clock; an outage is never opened before the threshold has
// passed since its start.
func FuzzDetector(f *testing.F) {
	f.Add([]byte{1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 1, 5}, uint8(1))
	f.Add([]byte{0, 1, 5, 1, 3, 200, 2, 3, 200, 1, 3, 255, 2, 3, 255, 1, 3, 1, 2, 3, 1, 0, 2, 9, 2, 1, 0}, uint8(15))
	f.Add([]byte{1, 0, 3, 2, 3, 3, 2, 3, 130, 2, 3, 130, 2, 3, 3, 1, 1, 140}, uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, seconds uint8) {
		clk := tbclock.New(bedStart, nil)
		boot, _ := clk.Boot()
		fz := &fuzzRun{t: t, origin: clk.Mono(), threshold: time.Duration(seconds%20+1) * time.Second}
		fz.d = New(Config{Roles: []Role{Gateway, Public, Public}, Threshold: fz.threshold, MaxGap: 3 * time.Second, RefMono: fz.origin,
			RefBoot: boot, BootOK: true})
		for i := 0; i+2 < len(data); i += 3 {
			fz.step(int(data[i]%3), result.Outcome(data[i+1]%4), data[i+2])
		}
		if c := fz.d.Counts(); c.LineMacro < c.Outages-b2u(fz.open) {
			t.Fatalf("counts %+v", c)
		}
	})
}

// fuzzRun is one stream and what the test knows of it.
type fuzzRun struct {
	t         *testing.T
	d         *Detector
	origin    clockMono
	threshold time.Duration
	now       time.Duration
	open      bool
}

// step feeds one result: sent now after moving the clock by lag x 20 ms (lag below 128), or
// sent up to 2.5 s ago (known late).
func (fz *fuzzRun) step(target int, o result.Outcome, lag byte) {
	var tx time.Duration
	if d := time.Duration(lag) * 20 * time.Millisecond; lag < 128 {
		fz.now += d
		tx = fz.now
	} else {
		tx = max(fz.now-(d-128*20*time.Millisecond), 0)
	}
	ev, ok := fz.d.Feed(result.Result{Target: target, Outcome: o, TxMono: fz.origin.Add(tx), TxWallMs: at(tx.Milliseconds())})
	if !ok {
		return
	}
	if target == 0 || o == result.NotMeasured && ev.Row.End != EndProbeStopped {
		fz.t.Fatalf("event %+v on a result of target %d with outcome %d", ev, target, o)
	}
	switch ev.Kind {
	case Opened:
		fz.opened(ev.Row, o)
	case Closed:
		fz.closed(ev.Row, o, tx)
	default:
		fz.t.Fatalf("event %+v", ev)
	}
	if _, is := fz.d.Open(); is != fz.open {
		fz.t.Fatalf("Open says %v after %+v", is, ev)
	}
}

func (fz *fuzzRun) opened(row Row, o result.Outcome) {
	late := row.StartTS > at(fz.now.Milliseconds()-fz.threshold.Milliseconds())
	// (the losses counted so far are not judged: they are counted in send order, and this
	// stream says nothing of what is in flight, so its late results are counted where they can)
	empty := row.EndTS != 0 || row.DurationMs != 0
	if fz.open || !o.Lost() || empty || late {
		fz.t.Fatalf("opened at %v (open %v, threshold %v) by outcome %d: %+v", fz.now, fz.open, fz.threshold, o, row)
	}
	fz.open = true
}

func (fz *fuzzRun) closed(row Row, o result.Outcome, tx time.Duration) {
	want := row
	want.EndTS, want.DurationMs, want.DurationSrc, want.ClockStep = at(tx.Milliseconds()), at(tx.Milliseconds())-row.StartTS, SrcMono, false
	if row.End == EndProbeStopped {
		// at its last proven loss: not before the threshold, not after the present
		o, want.EndTS, want.DurationMs = result.Answered, row.StartTS+row.DurationMs, row.DurationMs
		if row.DurationMs < fz.threshold.Milliseconds() || row.EndTS > at(fz.now.Milliseconds()) {
			fz.t.Fatalf("stopped at %v: %+v", fz.now, row)
		}
	}
	if !fz.open || o != result.Answered || row.DurationMs < 0 || row != want {
		fz.t.Fatalf("closed (open %v) by outcome %d sent at %v: %+v", fz.open, o, tx, row)
	}
	fz.open = false
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}
