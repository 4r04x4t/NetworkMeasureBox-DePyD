package outage

import (
	"testing"
	"time"

	"nmb/internal/probe/result"
	tbclock "nmb/internal/testbed/clock"
)

// FuzzDetector (M-02 6.2): any stream of results of a gateway and two public targets, in any
// order of send times. At most one outage is open; one opens only on a lost result of a public
// target and closes only on an answer of one; a result of the gateway and a result that was
// not measured never change the state; a row's end is its start plus its duration, on the
// monotonic clock; at the start every public target that is measured had MinProbes losses.
func FuzzDetector(f *testing.F) {
	f.Add([]byte{1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 2, 5, 2, 2, 5, 1, 1, 5}, uint8(1))
	f.Add([]byte{0, 1, 5, 1, 3, 200, 2, 3, 200, 1, 3, 255, 2, 3, 255, 1, 3, 1, 2, 3, 1, 0, 2, 9, 2, 1, 0}, uint8(15))
	f.Add([]byte{1, 0, 3, 2, 3, 3, 2, 3, 130, 2, 3, 130, 2, 3, 3, 1, 1, 140}, uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, seconds uint8) {
		clk := tbclock.New(bedStart, nil)
		origin := clk.Mono()
		boot, _ := clk.Boot()
		threshold := time.Duration(seconds%20+1) * time.Second
		d := New(Config{Roles: []Role{Gateway, Public, Public}, Threshold: threshold, MaxGap: 3 * time.Second, RefMono: origin, RefBoot: boot, BootOK: true})
		now, open := time.Duration(0), false
		var lostSince [3]int
		for i := 0; i+2 < len(data); i += 3 {
			target, o := int(data[i]%3), result.Outcome(data[i+1]%4)
			tx := now
			if step := time.Duration(data[i+2]) * 20 * time.Millisecond; data[i+2] < 128 {
				now += step
				tx = now
			} else {
				tx = max(now-(step-128*20*time.Millisecond), 0) // known late, by up to 2.5 s
			}
			ev, ok := d.Feed(result.Result{Target: target, Outcome: o, TxMono: origin.Add(tx), TxWallMs: bedStart.UnixMilli() + tx.Milliseconds()})
			switch {
			case o.Lost() && tx == now:
				lostSince[target]++
			case tx == now:
				lostSince[target] = 0
			}
			if !ok {
				continue
			}
			if target == 0 || o == result.NotMeasured {
				t.Fatalf("event %+v on a result of target %d with outcome %d", ev, target, o)
			}
			row := ev.Row
			switch ev.Kind {
			case Opened:
				if open || !o.Lost() || row.EndTS != 0 || row.DurationMs != 0 || row.LostTimeout+row.LostUnsendable < MinProbes {
					t.Fatalf("opened (open %v) by outcome %d: %+v", open, o, row)
				}
				if row.StartTS > bedStart.UnixMilli()+now.Milliseconds()-threshold.Milliseconds() {
					t.Fatalf("opened %v after its start, threshold %v: %+v", now, threshold, row)
				}
				open = true
			case Closed:
				if !open || o != result.Answered || row.DurationMs < 0 || row.EndTS != row.StartTS+row.DurationMs ||
					row.DurationSrc != SrcMono || row.EndTS != bedStart.UnixMilli()+tx.Milliseconds() || row.ClockStep {
					t.Fatalf("closed (open %v) by outcome %d sent at %v: %+v", open, o, tx, row)
				}
				open = false
			default:
				t.Fatalf("event %+v", ev)
			}
			if _, is := d.Open(); is != open {
				t.Fatalf("Open says %v after %+v", is, ev)
			}
		}
		c := d.Counts()
		if c.LineMacro < c.Outages-b2u(open) {
			t.Fatalf("counts %+v", c)
		}
	})
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}
