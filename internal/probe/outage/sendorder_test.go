package outage

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Package M-02a-fix3 (KF-0506): the decision is read from the results in send order, so the
// same requests with the same outcomes give the same outages in whatever order the outcomes
// become known. The reference here reads the script alone, round by round and target by
// target, with no notion of an outcome's time.

// refRow is an outage of the reference: start and end in ms, and whether the probe stopped.
type refRow struct {
	start, end int64
	stopped    bool
}

type refTarget struct {
	n, first, last, prev int
	blind                bool
	blindSince, ans      int
	hasAns               bool
}

// ref is the reference's state: the targets, and the open outage.
type ref struct {
	ts              []refTarget
	roles           []Role
	public          bool
	thrTicks        int
	open            bool
	start, lastLoss int
	out             []refRow
}

// reference decides the script by the brief's rules (M02A-R2 to R10) in send order.
func reference(rows []string, roles []Role, thrTicks int) []refRow {
	r := &ref{ts: make([]refTarget, len(rows)), roles: roles, public: slices.Contains(roles, Public), thrTicks: thrTicks}
	for i := range r.ts {
		r.ts[i].prev = -1
	}
	for k := range len(rows[0]) {
		for i := range rows {
			if c := rows[i][k]; c != '.' {
				r.send(k, i, c)
			}
		}
	}
	return r.out
}

func (r *ref) deciding(i int) bool { return r.roles[i] == Public || !r.public }

func (r *ref) end(tick int, stopped bool) {
	r.out, r.open = append(r.out, refRow{int64(r.start) * 500, int64(tick) * 500, stopped}), false
}

// send takes the request of tick k to target i with the outcome c.
func (r *ref) send(k, i int, c byte) {
	t, deciding := &r.ts[i], r.deciding(i)
	if hole := t.prev >= 0 && k-t.prev >= 4; hole { // more than the gap bound of three intervals
		if t.n = 0; r.open && deciding {
			r.end(r.lastLoss, true)
		}
	}
	t.prev = k
	switch c {
	case 'T', 'U':
		r.loss(k, t, deciding)
	case 'N':
		if t.n = 0; !t.blind {
			t.blind, t.blindSince = true, k
		}
		if r.open && deciding && refAllBlind(r.ts, r.roles, r.public, k) {
			r.end(r.lastLoss, true)
		}
	default: // answered, at once or late
		t.n, t.blind, t.ans, t.hasAns = 0, false, k, true
		if r.open && deciding {
			r.end(k, false)
		}
	}
}

func (r *ref) loss(k int, t *refTarget, deciding bool) {
	if t.n == 0 {
		t.first = k
	}
	t.n, t.last, t.blind = t.n+1, k, false
	if !deciding {
		return
	}
	if r.open {
		r.lastLoss = k
	} else if s, down := refDown(r.ts, r.roles, r.public, r.thrTicks); down {
		r.open, r.start, r.lastLoss = true, s, k
	}
}

// refDown: every measured deciding target is in a run of three losses that reaches the
// threshold past the latest of their first losses; an unmeasured one has not answered since.
func refDown(ts []refTarget, roles []Role, public bool, thrTicks int) (start int, down bool) {
	start = -1
	for i, t := range ts {
		if deciding := roles[i] == Public || !public; !deciding || t.blind {
			continue
		}
		if t.n == 0 {
			return 0, false
		}
		start = max(start, t.first)
	}
	for i, t := range ts {
		deciding := roles[i] == Public || !public
		switch {
		case !deciding:
		case t.blind && t.hasAns && t.ans >= start:
			return 0, false
		case !t.blind && (t.n < MinProbes || t.last-start < thrTicks):
			return 0, false
		}
	}
	return start, start >= 0
}

func refAllBlind(ts []refTarget, roles []Role, public bool, k int) bool {
	for i, t := range ts {
		if deciding := roles[i] == Public || !public; deciding && (!t.blind || k-t.blindSince < 4) {
			return false
		}
	}
	return true
}

// outagesOf plays the script in the order given and returns its outages as the reference
// writes them, with the whole rows and the counters as text for the comparison between orders.
func outagesOf(t *testing.T, order int, roles []Role, rows []string, thrTicks int) (got []refRow, all string) {
	t.Helper()
	b := newBed(t, half, time.Duration(thrTicks)*half, roles...)
	b.playIn(order, rows...)
	b.idle(echoTimeout)
	var sb strings.Builder
	for _, e := range b.events {
		row := e.ev.Row
		if e.ev.Kind == Closed {
			got = append(got, refRow{rel(row.StartTS), rel(row.EndTS), row.End != ""})
		}
		fmt.Fprintf(&sb, "%d %+v\n", e.ev.Kind, row)
	}
	c := b.d.Counts()
	if c.Unordered != 0 {
		t.Fatalf("order %d: %d results out of order: %q", order, c.Unordered, rows)
	}
	fmt.Fprintf(&sb, "%+v", c)
	return got, sb.String()
}

// sameInEveryOrder plays the script in the three orders of a tick: the events with their
// whole rows and the counters are the same, and the outages are the reference's.
func sameInEveryOrder(t *testing.T, roles []Role, rows []string, thrTicks int) (outages int, ok bool) {
	t.Helper()
	want := reference(rows, roles, thrTicks)
	var first string
	for order := range orders {
		got, all := outagesOf(t, order, roles, rows, thrTicks)
		if order == 0 {
			first = all
		}
		if all != first {
			t.Errorf("%q: order %d differs from order 0:\n%s\nagainst\n%s", rows, order, all, first)
			return 0, false
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q order %d: outages %+v, the reference has %+v", rows, order, got, want)
			return 0, false
		}
	}
	return len(want), true
}

// F2-1 of the recheck of package M-02a-fix2: 16.5 s of loss with refused sends and timeouts
// in turns at the end is an outage in every order (before, only when the timeouts were handed
// over before the round's refused sends), and so is a loss whose 15 s are complete only with
// a timeout that is known after the answer.
func TestOutageInEveryOrder(t *testing.T) {
	for _, c := range []struct {
		script     string
		start, end int64
	}{
		{"AA" + rep("U", 29) + "TUTU" + rep("A", 6), 1000, 17_500},
		{"AA" + rep("T", 31) + rep("A", 6), 1000, 16_500},       // the last three timeouts are known after the answer
		{"AA" + rep("T", 33) + rep("A", 6), 1000, 17_500},       // the one that completes the 15 s is due with the answer
		{"AA" + rep("U", 30) + "T" + rep("A", 6), 1000, 16_500}, // 15.0 s only with the timeout
	} {
		for order := range orders {
			b := newBed(t, half, thr, Public)
			b.playIn(order, c.script)
			b.idle(echoTimeout)
			if b.kinds() != "OC" || rel(b.events[1].ev.Row.StartTS) != c.start || rel(b.events[1].ev.Row.EndTS) != c.end {
				t.Errorf("%q order %d: events %q %+v, want one outage from %d to %d ms", c.script, order, b.kinds(), b.events, c.start, c.end)
			}
		}
	}
	// 14.5 s is none
	for order := range orders {
		b := newBed(t, half, thr, Public)
		b.playIn(order, "AA"+rep("T", 30)+rep("A", 6))
		b.idle(echoTimeout)
		b.want("")
	}
}

// Every script of one target over answers, timeouts, refused sends, unmeasured requests and
// ticks with no request, and over answers at once and late, timeouts and ticks with no
// request (6 ticks each), and every script of two targets over answers, timeouts and refused
// sends (4 ticks each), with a threshold of 1 s: the same in the three orders, and the
// reference's outages.
func TestEveryScriptInEveryOrder(t *testing.T) {
	n, outages := 0, 0
	for _, alphabet := range []string{"ATUN.", "ALT."} {
		eachScript(alphabet, 6, func(s string) {
			if found, ok := sameInEveryOrder(t, []Role{Public}, []string{"AA" + s + "AAAA"}, 2); ok {
				n, outages = n+1, outages+found
			}
		})
	}
	eachScript("ATU", 8, func(s string) {
		rows := []string{"A" + s[:4] + "AAAA", "A" + s[4:] + "AAAA"}
		if found, ok := sameInEveryOrder(t, []Role{Public, Public}, rows, 2); ok {
			n, outages = n+1, outages+found
		}
	})
	if t.Failed() || outages < 3000 {
		t.Fatalf("%d scripts agree, with %d outages", n, outages)
	}
}

// lineScript is a random line of 1 to 3 targets (the first sometimes a gateway) over 160
// ticks: up, down or flaky for stretches, with stalls of the whole probe, unmeasured requests
// and answers that take 1.4 s.
func lineScript(seed uint64) (roles []Role, rows []string) {
	rnd := rand.New(rand.NewPCG(seed, 41)) // #nosec G404 -- a fixed-seed script, the same every run
	roles = make([]Role, 1+rnd.IntN(3))
	if len(roles) > 1 && rnd.IntN(4) == 0 {
		roles[0] = Gateway
	}
	raw := make([][]byte, len(roles))
	for len(raw[0]) < 160 {
		letters := []string{"AAAAAAAAAAL", "TTTTUUN", "TTTTTTTTU", "UUUUUUUT", "ATULTU"}[rnd.IntN(5)]
		for range 1 + rnd.IntN(50) {
			for i := range raw {
				raw[i] = append(raw[i], letters[rnd.IntN(len(letters))])
			}
		}
		for range rnd.IntN(4) * rnd.IntN(4) {
			for i := range raw {
				raw[i] = append(raw[i], '.')
			}
		}
	}
	for i := range raw {
		rows = append(rows, string(raw[i])+rep("A", 6))
	}
	return roles, rows
}

func TestRandomLinesInEveryOrder(t *testing.T) {
	outages := 0
	for seed := uint64(1); seed <= 500; seed++ {
		roles, rows := lineScript(seed)
		found, _ := sameInEveryOrder(t, roles, rows, 30)
		outages += found
	}
	if t.Failed() || outages < 300 {
		t.Fatalf("%d outages", outages)
	}
}

// F2-3 of the recheck: the stop between two runs of the probe is judged at the new run's
// first result, by its send time. The state file is read at the start; when the first request
// is sent more than 120 s after the saved last loss (the probe started and sent nothing for a
// long time), the outage is not carried on: it ends where the run before left it.
func TestRestartThenNothingForALongTime(t *testing.T) {
	for _, c := range []struct {
		wait    time.Duration
		carried bool
	}{{60 * time.Second, true}, {89 * time.Second, true}, {91 * time.Second, false}, {300 * time.Second, false}} {
		b := openBed(t)
		if evs := b.restart(30 * time.Second); len(evs) != 1 || evs[0].Kind != Resumed {
			t.Fatalf("resume %+v", evs)
		}
		b.idle(c.wait) // the last loss was sent at 19.5 s, the new run starts at 50 s
		row := rep("U", 20) + "A"
		b.play(row, row)
		b.want("C")
		got := b.events[0].ev.Row
		if c.carried && (got.End != "" || got.DurationMs != (60*time.Second+c.wait).Milliseconds() || b.d.Counts().Gaps != 0) {
			t.Errorf("after %v: row %+v, gaps %d, want it carried on to the answer", c.wait, got, b.d.Counts().Gaps)
		}
		if !c.carried && (got.End != EndProbeStopped || got.DurationMs != 19_500 || got.LostUnsendable != 80 || b.d.Counts().Gaps != 1) {
			t.Errorf("after %v: row %+v, gaps %d, want it ended at the last loss of the run before", c.wait, got, b.d.Counts().Gaps)
		}
	}
}

// One result can make more transitions than are handed over at once (a request that was in
// flight for long, with a threshold of 1 s): none is lost, and they come in their order.
func TestManyTransitionsFromOneResult(t *testing.T) {
	b := newBed(t, half/2, 2*half, Public)
	stuck := true
	boot, _ := b.clk.Boot()
	first := b.clk.Mono()
	b.d = New(Config{Roles: []Role{Public}, Threshold: 2 * half, MaxGap: 3 * half / 2, RefMono: first, RefBoot: boot, BootOK: true, Window: 64,
		InFlight: func(int) clock.Mono {
			if stuck {
				return first // the first request has no outcome yet
			}
			return clock.Mono{}
		}})
	b.clk.Advance(half / 2)
	b.play(rep("UUUUUA", 6))
	b.want("")
	stuck = false
	b.feed(result.Result{Outcome: result.Answered, TxMono: first, TxWallMs: bedStart.UnixMilli()})
	if got := b.kinds(); got != rep("OC", 6) || b.d.Counts().Outages != 6 {
		t.Fatalf("events %q, want six outages opened and closed", got)
	}
}

// A gateway takes no part in the decision: a hole in its sends does not end an outage, its
// answer does not make the line "up" while the outage is open, and with no deciding sample the
// line is unknown however the gateway answers. Its answer says where the loss lies only when
// it is recent: one of 20 s before the proof says nothing.
func TestGatewayTakesNoPart(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public)
	b.play(rep("A", 36)+"....."+rep("A", 12), rep("U", 50)+"AAA")
	b.want("OC")
	if row := b.events[1].ev.Row; row.End != "" || row.DurationMs != 25_000 || row.Cause != CauseGatewayAnswers {
		t.Fatalf("row %+v, want it ended by the public answer after 25 s", row)
	}
	b = newBed(t, half, thr, Gateway, Public)
	b.play(rep("A", 36), rep("U", 36))
	b.want("O")
	if got := b.d.LineState(b.clk.Mono()); got != LineDown {
		t.Fatalf("line %s with the outage open and the gateway answering", got)
	}
	b = newBed(t, half, thr, Gateway, Public)
	b.play(rep("A", 10), rep(".", 10))
	if got := b.d.LineState(b.clk.Mono()); got != LineUnknown {
		t.Fatalf("line %s with no deciding sample", got)
	}
	b = newBed(t, half, thr, Gateway, Public)
	b.play("AA"+rep("N", 80), rep("A", 42)+rep("U", 40))
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseAllLost {
		t.Fatalf("cause %s with a gateway that answered 20 s before the outage and is unmeasured since", row.Cause)
	}
}

// An answer that comes too late for the order (the window had to let later results pass) still
// ends the open outage: no outage runs on past an answer that is known.
func TestAnswerOutOfOrderEndsTheOutage(t *testing.T) {
	b := newBed(t, half, thr, Public)
	boot, _ := b.clk.Boot()
	b.d = New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: true})
	b.play(rep("U", 40)) // an engine that names nothing in flight: every result is applied at once
	b.want("O")
	b.feed(result.Result{Outcome: result.Answered, TxMono: b.origin.Add(-time.Second), TxWallMs: at(-1000)})
	b.want("O") // (one sent before the outage began ends nothing)
	b.feed(result.Result{Outcome: result.Answered, TxMono: b.origin.Add(19250 * time.Millisecond), TxWallMs: at(19_250)})
	b.want("OC")
	if row := b.events[1].ev.Row; row.DurationMs != 19_250 || b.d.Counts().Unordered != 2 {
		t.Fatalf("row %+v, counts %+v", row, b.d.Counts())
	}
}

// A line episode that waits is counted when an outage opens that starts after it: targets 0
// and 1 are lost from 1.0 s, target 0 is unmeasured from 2.5 s (the episode of 1.0 to 2.0 s
// waits for target 1's run); target 2 is unmeasured to 2.5 s and lost from 3.0 s, where the
// outage of targets 1 and 2 starts.
func TestWaitingLineEpisodeBeforeAnOutage(t *testing.T) {
	b := newBed(t, half, thr, Public, Public, Public)
	b.play("AA"+"UUU"+rep("N", 40), "AA"+rep("U", 43), rep("N", 6)+rep("U", 39))
	b.want("O")
	if c := b.d.Counts(); rel(b.events[0].ev.Row.StartTS) != 3000 || c.LineMicro != 1 || b.d.nWaiting != 0 {
		t.Fatalf("open %+v, counts %+v, %d waiting", b.events[0].ev.Row, c, b.d.nWaiting)
	}
}

// R15's limit is "at most 120 s": a new run's first request sent exactly 120 s after the saved
// last loss (19.5 s) carries the outage on; one sent 1 ms later finds it ended (M-02a-fix3
// round 2, the verifier's boundary).
func TestRestartAtExactlyTheLimit(t *testing.T) {
	for _, c := range []struct {
		wait    time.Duration
		carried bool
	}{{89500 * time.Millisecond, true}, {89501 * time.Millisecond, false}} {
		b := openBed(t)
		if evs := b.restart(30 * time.Second); len(evs) != 1 || evs[0].Kind != Resumed {
			t.Fatalf("resume %+v", evs)
		}
		b.idle(c.wait) // the new run's first request: 50 s + wait, the last loss 19.5 s
		row := rep("U", 20) + "A"
		b.play(row, row)
		b.want("C")
		got := b.events[0].ev.Row
		after := 30500*time.Millisecond + c.wait
		if c.carried && (got.End != "" || b.d.Counts().Gaps != 0) {
			t.Errorf("first request %v after the last loss: row %+v, gaps %d, want it carried on", after, got, b.d.Counts().Gaps)
		}
		if !c.carried && (got.End != EndProbeStopped || got.DurationMs != 19_500 || b.d.Counts().Gaps != 1) {
			t.Errorf("first request %v after the last loss: row %+v, gaps %d, want it ended", after, got, b.d.Counts().Gaps)
		}
	}
}

// cause's "not down" term is reachable: a gateway answer and a gateway loss sent at the same
// instant (an engine that names nothing in flight applies both), then every target lost at 0,
// 1, 2 and 3 s with a threshold of 3 s. The gateway's run begins at its answer and reaches the
// threshold: it is down, and its answer says nothing (M-02a-fix3 round 3).
func TestDownGatewayAnsweredAtItsFirstLoss(t *testing.T) {
	b := newBed(t, half, thr, Gateway, Public, Public)
	boot, _ := b.clk.Boot()
	b.d = New(Config{Roles: []Role{Gateway, Public, Public}, Threshold: 3 * time.Second, MaxGap: 3 * time.Second,
		RefMono: b.origin, RefBoot: boot, BootOK: true})
	send := func(target int, o result.Outcome, sec int) {
		b.feed(result.Result{Target: target, Outcome: o, TxMono: b.origin.Add(time.Duration(sec) * time.Second), TxWallMs: at(int64(sec) * 1000)})
	}
	send(0, result.Answered, 0)
	for sec := 0; sec <= 3; sec++ {
		for i := range 3 {
			send(i, result.LostUnsendable, sec)
		}
	}
	b.want("O")
	if row := b.events[0].ev.Row; row.Cause != CauseAllLost {
		t.Fatalf("cause %s with the gateway down since its answer", row.Cause)
	}
}
