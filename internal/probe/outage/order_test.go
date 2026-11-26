package outage

import (
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// What is counted does not depend on the order in which the outcomes are known (package
// M-02a-fix1 round 2; KF-0500, KF-0501): every stream is played in the three orders a tick
// can have, and judged by an oracle that reads the script in send order.

// The order of a tick. The bed's own: the timeouts that are due, then the tick's requests.
// M-01's engine with a timer that is on time: the refused sends, the timeouts that are due,
// the answers (an answer takes a round trip). An engine whose loop is late: the answer of
// the tick before the timeout that is due at the same instant.
const (
	orderBed = iota
	orderExpiryThenAnswer
	orderAnswerThenExpiry
	orders
)

// playIn is play with the tick's order given. In the engine's orders the requests that are
// answered are in flight while the tick's other outcomes are handed over.
func (b *bed) playIn(order int, rows ...string) {
	b.t.Helper()
	if order == orderBed {
		b.play(rows...)
		return
	}
	for k := 0; k < len(rows[0]); k++ {
		due := b.clk.Mono()
		if order == orderAnswerThenExpiry {
			due = due.Add(-time.Nanosecond) // before the timeouts that are due now
		}
		for i, row := range rows {
			if row[k] == 'A' {
				r := result.Result{Target: i, Outcome: result.Answered, TxMono: b.clk.Mono(), TxWallMs: b.clk.Wall().UnixMilli()}
				b.queue = append(b.queue, queued{due: due, r: r})
			}
		}
		for i, row := range rows {
			if row[k] != 'A' {
				b.send(i, row[k])
			}
		}
		b.deliver()
		b.clk.Advance(b.interval)
	}
	b.deliver()
}

// oracle reads one target's script in send order: a loss period is a maximal run of T and U
// (RFC 3357 section 4), ended by an A or an N, or by more than three ticks with no request at
// all (the gap bound); it is macro when its first and last loss are at least 5 s apart.
func oracle(script string, interval time.Duration) (micro, macro uint64) {
	first, last := -1, -1
	for k := 0; k < len(script); k++ {
		lost := script[k] == 'T' || script[k] == 'U'
		ends := first >= 0 && (script[k] == 'A' || script[k] == 'N' || script[k] != '.' && k-last > 3)
		if ends {
			if time.Duration(last-first)*interval >= MacroSpan {
				macro++
			} else {
				micro++
			}
			first = -1
		}
		if lost && first < 0 {
			first = k
		}
		if script[k] != '.' {
			last = k
		}
	}
	return micro, macro
}

// eachScript calls fn with every string of the length over the alphabet.
func eachScript(alphabet string, length int, fn func(string)) {
	buf := make([]byte, length)
	var rec func(int)
	rec = func(at int) {
		if at == length {
			fn(string(buf))
			return
		}
		for i := range len(alphabet) {
			buf[at] = alphabet[i]
			rec(at + 1)
		}
	}
	rec(0)
}

// Every stream of one target of 12 ticks of answers and timeouts, and of 8 ticks with
// refused sends and unmeasured requests too, at 500 ms and at 250 ms (the echo timeout is
// three and six intervals), in every order: the target's episodes are the oracle's, and with
// one deciding target the line's episodes are the same.
func TestEpisodesInSendOrder(t *testing.T) {
	sets := []struct {
		alphabet string
		length   int
	}{{"AT", 12}, {"ATU", 8}, {"ATUN", 6}, {"AT.", 8}}
	for i := range 2 * orders * len(sets) {
		interval, order, set := half/time.Duration(1+i%2), i/2%orders, sets[i/(2*orders)]
		if n, bad := enumerate(t, interval, order, set.alphabet, set.length); bad > 0 {
			t.Errorf("interval %v order %d alphabet %q: %d of %d streams miscounted", interval, order, set.alphabet, bad, n)
		}
	}
}

// enumerate plays every script of the set between answers and counts those whose episodes
// are not the oracle's.
func enumerate(t *testing.T, interval time.Duration, order int, alphabet string, length int) (n, bad int) {
	eachScript(alphabet, length, func(s string) {
		n++
		script := "AA" + s + rep("A", 8)
		b := newBed(t, interval, thr, Public)
		b.playIn(order, script)
		b.idle(echoTimeout)
		micro, macro := oracle(script, interval)
		c := b.d.Counts()
		c.Gaps = 0 // (a hole in the script is counted there; not this test's)
		if c == (Counts{TargetMicro: micro, TargetMacro: macro, LineMicro: micro, LineMacro: macro}) {
			return
		}
		if bad++; bad <= 3 {
			t.Errorf("interval %v order %d %q: counts %+v, send order has %d micro and %d macro", interval, order, script, c, micro, macro)
		}
	})
	return n, bad
}

// The class is the span in send order (brief D5): a loss of 5.0 s is macro though the last
// second and a half of it is known only after the answer that ends it; 4.5 s is micro.
func TestEpisodeClassInSendOrder(t *testing.T) {
	for order := range orders {
		for lost, want := range map[int]Counts{10: {LineMicro: 1, TargetMicro: 2}, 11: {LineMacro: 1, TargetMacro: 2}} {
			b := newBed(t, half, thr, Public, Public)
			row := "AA" + rep("T", lost) + rep("A", 6)
			b.playIn(order, row, row)
			b.idle(echoTimeout)
			if c := b.d.Counts(); c != want {
				t.Errorf("order %d, %d ticks lost: counts %+v, want %+v", order, lost, c, want)
			}
		}
	}
}

// MAJOR-1 of the independent check: the target whose answer ends the outage has a refused
// send and another answer while its requests sent before the end are in flight. That small
// episode is one micro episode; the late timeouts are the outage's, in its episode and row.
func TestEpisodeAfterTheEndTakesNothing(t *testing.T) {
	for _, c := range []struct {
		interval time.Duration
		lost     int
	}{{half / 2, 80}, {half, 40}} {
		for order := range orders {
			b := newBed(t, c.interval, thr, Public)
			b.playIn(order, rep("A", 4)+rep("T", c.lost)+"AUA"+rep("A", 10))
			b.idle(echoTimeout)
			b.want("OC")
			if row := b.events[1].ev.Row; row.LostTimeout != int64(c.lost) || row.LostUnsendable != 0 {
				t.Errorf("interval %v order %d: row %+v, want %d timeouts", c.interval, order, row, c.lost)
			}
			if got := b.d.Counts(); got != (Counts{Outages: 1, LineMacro: 1, LineMicro: 1, TargetMacro: 1, TargetMicro: 1}) {
				t.Errorf("interval %v order %d: counts %+v, want the outage's macro episode and the refused send's micro", c.interval, order, got)
			}
		}
	}
}

// MINOR-2: a request that was not measured, on a target still in its run after the end,
// ends that run once: one macro episode of each target, no micro.
func TestNotMeasuredAfterTheEnd(t *testing.T) {
	for order := range orders {
		b := newBed(t, half, thr, Public, Public)
		b.playIn(order, rep("A", 4)+rep("T", 40)+rep("A", 8), rep("A", 4)+rep("T", 41)+"N"+rep("A", 6))
		b.idle(echoTimeout)
		b.want("OC")
		if row := b.events[1].ev.Row; row.LostTimeout != 80 || row.DurationMs != 20_000 {
			t.Errorf("order %d: row %+v", order, row)
		}
		if c := b.d.Counts(); c != (Counts{Outages: 1, LineMacro: 1, TargetMacro: 2}) {
			t.Errorf("order %d: counts %+v", order, c)
		}
	}
}

// The 200 scripted outages of TestRowAndEpisodesOfRandomOutages in the engine's two orders.
func TestRandomOutagesInEveryOrder(t *testing.T) {
	for order := orderExpiryThenAnswer; order < orders; order++ {
		for seed := uint64(1); seed <= 200; seed++ {
			o := scriptOutage(seed)
			b := newBed(t, half, thr, make([]Role, len(o.rows))...)
			b.playIn(order, o.rows...)
			b.idle(echoTimeout)
			checkScripted(t, b, o, seed)
		}
	}
}

// With nothing in flight the answer that ends the outage is applied by its own Feed: the row
// is made at the answer's instant. A request in flight that was sent before the answer keeps
// it waiting until its outcome is known, also a gateway's (the cause of an outage is read in
// the same order): here the gateway's timeout of 19.5 s, to 21.0 s.
func TestRowIsMadeWhenNothingBeforeItsEndIsInFlight(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.play(rep("U", 40) + "A")
	b.want("OC")
	if c := b.events[1]; c.at != 20*time.Second || c.ev.Row.LostUnsendable != 40 {
		t.Fatalf("close %+v, want it at 20 s with 40 refused sends", c)
	}
	b = newBed(t, half, thr, Gateway, Public)
	b.play(rep("T", 40)+"AAAA", rep("U", 40)+"AAAA")
	b.want("OC")
	if c := b.events[1]; c.at != 21*time.Second || c.ev.Row.DurationMs != 20_000 || c.ev.Row.LostUnsendable != 40 {
		t.Fatalf("close %+v, want it at 21 s, 20 s long", c)
	}
}

// With a threshold below the echo timeout one batch of results can end an outage and open the
// next: both transitions are handed over, in their order (Feed, then More).
func TestTwoTransitionsFromOneResult(t *testing.T) {
	b := newBed(t, half/2, half, Public, Public)
	// both are refused from 0.5 s (the outage opens at 1.0 s) and lost by timeout at 1.5 and
	// 1.75 s; target 0 answers at 2.0 s and is refused again, target 1 is refused on and on.
	// The answer waits for the timeouts, to 3.25 s; behind it wait the refused sends that
	// prove the line down again from 2.25 s
	b.play("AA"+"UUUUTT"+"A"+rep("U", 8), "AA"+"UUUUTT"+rep("U", 9))
	b.want("OCO")
	first, second := b.events[1], b.events[2]
	if row := first.ev.Row; rel(row.StartTS) != 500 || rel(row.EndTS) != 2000 || row.LostTimeout != 4 || row.LostUnsendable != 8 {
		t.Fatalf("first row %+v, want 4 timeouts and 8 refused sends from 500 to 2000 ms", row)
	}
	if first.at != second.at || rel(second.ev.Row.StartTS) != 2250 {
		t.Fatalf("the second outage: %+v after %+v, want it from 2250 ms, made by the same result", second, first)
	}
}

// A target that is not measured takes no part in the line's episode, and one that answers
// ends it: target 1 is unmeasured but for one answer at 2.0 s, target 0 is lost from 1.0 to
// 3.5 s. Two line episodes, one episode of target 0.
func TestLineEpisodeAndAnUnmeasuredTarget(t *testing.T) {
	for order := range orders {
		b := newBed(t, half, thr, Public, Public)
		b.playIn(order, "AATTTTTTAAAA", "NNNNANNNNNNN")
		b.idle(echoTimeout)
		if c := b.d.Counts(); c != (Counts{LineMicro: 2, TargetMicro: 1}) {
			t.Errorf("order %d: counts %+v, want two line episodes and one of the target", order, c)
		}
	}
}

// The window is fixed memory: when more results wait for an older request than it holds, the
// oldest is counted without waiting, and New refuses a window out of its range.
func TestWindowIsBounded(t *testing.T) {
	b := newBed(t, half, thr, Public)
	boot, _ := b.clk.Boot()
	stuck := b.clk.Mono()
	cfg := Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: stuck, RefBoot: boot, BootOK: true, Window: 2,
		InFlight: func(int) clock.Mono { return stuck }} // a request that never gets its outcome
	b.d = New(cfg)
	b.play("AAUUAAAA")
	if c := b.d.Counts(); c != (Counts{LineMicro: 1, TargetMicro: 1, Unordered: 6}) || b.d.Window() != 2 {
		t.Fatalf("counts %+v with a window of %d", c, b.d.Window())
	}
	for _, w := range []int{-1, MaxWindow + 1} {
		cfg.Window = w
		if New(cfg) != nil {
			t.Fatalf("a window of %d was taken", w)
		}
	}
}
