package outage

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/result"
)

// Holes in the sends (package M-02a-fix2, KF-0503; M02A-R10): judged by send time, in every
// order of the outcomes. The oracles here read the script, which is the list of sends.

// holeTicks is the least distance in ticks between two sends that is a hole (more than the
// bed's gap bound of three intervals).
const holeTicks = 4

// The major of the recheck: a hole is not seen when the first request after it is in flight
// (a timeout) and a later one is known first. Unobserved time of any length then counted as
// outage time: five losses made an outage of 62.5 s, and an open outage ran on over 60 s
// with no request.
func TestHoleBehindARequestInFlight(t *testing.T) {
	for order := range orders {
		for _, script := range []string{
			"AA" + "UU" + rep(".", 120) + "TUU" + rep("A", 8),
			"AA" + "TT" + rep(".", 40) + "TU" + rep("A", 8),
			"AA" + "U" + rep(".", 40) + "TU" + rep("A", 8),
			"AA" + rep("T", 10) + "....." + rep("T", 20) + rep("A", 6),
		} {
			b := newBed(t, half, thr, Public)
			b.playIn(order, script)
			b.idle(echoTimeout)
			b.want("")
			if c := b.d.Counts(); c.Gaps != 1 || c.Outages != 0 {
				t.Errorf("order %d %q: counts %+v, want one gap and no outage", order, script, c)
			}
		}
		// an open outage, 60 s with no request, a timeout, answers: it ends where the probe
		// stopped observing (the refused send of 20.5 s), and the timeout after the hole is
		// no loss of it
		b := newBed(t, half, thr, Public)
		b.playIn(order, "AA"+rep("U", 40)+rep(".", 120)+"T"+rep("A", 8))
		b.idle(echoTimeout)
		b.want("OC")
		wantRow(t, "stopped at the hole", b.events[1].ev.Row, Row{StartTS: at(1000), EndTS: at(20_500), DurationMs: 19_500, DurationSrc: SrcMono,
			Cause: CauseAllLost, LostUnsendable: 40, End: EndProbeStopped})
		if c := b.d.Counts(); c.Gaps != 1 || b.events[1].at > 82*time.Second {
			t.Errorf("order %d: counts %+v, row made at %v, want it at the first result after the hole", order, c, b.events[1].at)
		}
	}
}

// After a hole the line can be proven down again, from the first request after the hole: the
// timeout that is known last begins the run, and a loss of before the hole joins nothing.
func TestOutageAfterAHole(t *testing.T) {
	for order := range orders {
		b := newBed(t, half, thr, Public)
		b.playIn(order, "AA"+rep("U", 40)+rep(".", 120)+"T"+rep("U", 30)+rep("A", 6))
		b.idle(echoTimeout)
		b.want("OCOC")
		first, second := b.events[1].ev.Row, b.events[3].ev.Row
		if first.End != EndProbeStopped || rel(first.EndTS) != 20_500 || rel(second.StartTS) != 81_000 || rel(second.EndTS) != 96_500 ||
			second.LostTimeout != 1 || second.LostUnsendable != 30 || second.End != "" {
			t.Errorf("order %d: rows %+v and %+v, want the first to 20.5 s and the second from 81.0 to 96.5 s", order, first, second)
		}
	}
	// by hand: the last request before the hole is in flight over it (an interval of 100 ms:
	// the gap bound is 300 ms, the echo timeout 1.5 s) and times out after the run behind the
	// hole has begun: it is no loss of that run
	b := newBed(t, 100*time.Millisecond, time.Second, Public)
	b.queue = []queued{{r: result.Result{TxMono: b.origin.Add(100 * time.Millisecond)}}} // sent at 100 ms, in flight
	b.feedAt(sentAt{0, result.Answered}, sentAt{600, result.LostUnsendable}, sentAt{700, result.LostUnsendable})
	b.queue = nil
	b.feedAt(sentAt{100, result.LostTimeout})
	for ms := int64(800); ms <= 1600; ms += 100 {
		b.feedAt(sentAt{ms, result.LostUnsendable})
	}
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 600 || b.d.Counts().Gaps != 1 {
		t.Fatalf("open %+v, gaps %d, want the run from 600 ms, behind the hole", row, b.d.Counts().Gaps)
	}
}

// An engine that does not say which requests are in flight between two results is asked only
// whether an older one is (as before this package): a hole is then judged when none is.
func TestHoleWithoutTheEnginesList(t *testing.T) {
	for _, older := range []bool{false, true} {
		b := newBed(t, half, thr, Public)
		boot, _ := b.clk.Boot()
		oldest := clock.Mono{}
		b.d = New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: true,
			InFlight: func(int) clock.Mono { return oldest }})
		b.feedAt(sentAt{0, result.LostUnsendable})
		if older {
			oldest = b.origin.Add(time.Second)
		}
		b.feedAt(sentAt{3000, result.LostUnsendable})
		if gaps := b.d.Counts().Gaps; (gaps == 1) == older {
			t.Fatalf("an older request in flight %v: %d gaps", older, gaps)
		}
	}
}

// An engine whose list never ends (it names the same request again and again) is not walked
// for ever.
func TestHoleWalkIsBounded(t *testing.T) {
	b := newBed(t, half, thr, Public)
	boot, _ := b.clk.Boot()
	calls := 0
	b.d = New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: 3 * half, RefMono: b.clk.Mono(), RefBoot: boot, BootOK: true,
		InFlightAfter: func(_ int, after clock.Mono) clock.Mono { calls++; return after.Add(time.Nanosecond) }})
	b.feedAt(sentAt{0, result.LostUnsendable}, sentAt{60_000, result.LostUnsendable})
	if calls == 0 || calls > maxWalk {
		t.Fatalf("%d calls for one result", calls)
	}
}

// segment is a stretch of the script between answers and holes that holds losses.
type segment struct {
	first, last, n int  // ticks of the first and the last loss; the losses
	answer         int  // the tick of the answer that ends it; 0: a hole or the script's end does
	refusedOnly    bool // no timeout in the whole script before its end: every loss is known at once
}

// segments reads one target's script (answers, refused sends, timeouts, ticks with no
// request) in send order, and counts the holes.
func segments(script string) (out []segment, holes uint64) {
	cur, prev, timeout := segment{first: -1}, -1, false
	end := func(answer int) {
		if cur.first >= 0 {
			cur.answer, cur.refusedOnly = answer, !timeout
			out = append(out, cur)
		}
		cur = segment{first: -1}
	}
	for k := range len(script) {
		c := script[k]
		if c == '.' {
			continue
		}
		if prev >= 0 && k-prev >= holeTicks {
			holes++
			end(0)
		}
		prev = k
		switch {
		case c == 'A':
			end(k)
		case cur.first < 0:
			cur = segment{first: k, last: k, n: 1}
		default:
			cur.last, cur.n = k, cur.n+1
		}
		timeout = timeout || c == 'T'
	}
	end(0)
	return out, holes
}

// checkAgainstSends: every row is a segment's (it starts at the segment's first loss; an
// answer ends it at the segment's answer, else it ends probe_stopped inside the segment, at
// least the threshold long), so none reaches over a hole; the gaps counted are the holes; and
// a segment of refused sends only, three or more over the threshold, has its row, to its last
// loss when a hole ends it.
func checkAgainstSends(t *testing.T, b *bed, script string, threshold int) (bad bool) {
	t.Helper()
	segs, holes := segments(script)
	if got := b.d.Counts().Gaps; got != holes {
		bad = true
		t.Errorf("%q: %d gaps, the sends have %d holes", script, got, holes)
	}
	rows := map[int]Row{}
	for _, e := range b.events {
		if e.ev.Kind == Closed {
			rows[int(rel(e.ev.Row.StartTS)/500)] = e.ev.Row
		}
	}
	for _, s := range segs {
		row, has := rows[s.first]
		delete(rows, s.first)
		if why := s.misfit(row, has, threshold); why != "" {
			bad = true
			t.Errorf("%q: losses of ticks %d to %d (answer at %d), row %+v: %s", script, s.first, s.last, s.answer, row, why)
		}
	}
	for start, row := range rows {
		bad = true
		t.Errorf("%q: row %+v starts at tick %d, where no stretch of losses starts", script, row, start)
	}
	return bad
}

// misfit says why the row (has: there is one) is not the segment's; "" when it is.
func (s segment) misfit(row Row, has bool, threshold int) string {
	end := int(rel(row.EndTS) / 500)
	must := s.refusedOnly && s.n >= MinProbes && s.last-s.first >= threshold
	switch {
	case !has && must:
		return "refused sends over the threshold have no row"
	case !has:
		return ""
	case row.End == "" && end != s.answer:
		return "it does not end at the answer after its losses"
	case row.End == "":
		return ""
	case end > s.last || end-s.first < threshold:
		return "it ends outside its losses, or below the threshold"
	case must && (s.answer != 0 || end != s.last):
		return "a hole ended these refused sends: it must end at the last of them"
	}
	return ""
}

// Every script of one target over answers, refused sends, timeouts and ticks with no request
// (7 ticks; 9 without timeouts), in every order of a tick, with a threshold of 1 s.
func TestHolesAgainstTheSends(t *testing.T) {
	for i := range 2 * orders {
		alphabet, length, order := []string{"AUT.", "AU."}[i%2], 7+2*(i%2), i/2
		if n, bad := enumerateHoles(t, alphabet, length, order); bad > 0 {
			t.Fatalf("alphabet %q order %d: wrong among %d scripts", alphabet, order, n)
		}
	}
}

func enumerateHoles(t *testing.T, alphabet string, length, order int) (n, bad int) {
	t.Helper()
	const threshold = 2 // ticks
	eachScript(alphabet, length, func(s string) {
		script := "AA" + s + "AAAA"
		b := newBed(t, half, threshold*half, Public)
		b.playIn(order, script)
		b.idle(echoTimeout)
		if n++; bad < 3 && checkAgainstSends(t, b, script, threshold) {
			bad++
		}
	})
	return n, bad
}

// Stalls of the probe (no request to either target: the engine sends to every target in each
// round, or to none) in long random lines of two targets: no row holds a hole, and every hole
// is counted, once for each target.
func TestRandomLinesWithHoles(t *testing.T) {
	rows := 0
	for seed := uint64(1); seed <= 400; seed++ {
		rnd := rand.New(rand.NewPCG(seed, 31)) // #nosec G404 -- a fixed-seed script, the same every run
		script := []string{strings.Repeat("A", 4), strings.Repeat("A", 4)}
		for len(script[0]) < 200 {
			n, letters := 1+rnd.IntN(50), []string{"A", "TTU", "U", "ATU"}[rnd.IntN(4)]
			for range n {
				script[0] += string(letters[rnd.IntN(len(letters))])
				script[1] += string(letters[rnd.IntN(len(letters))])
			}
			hole := strings.Repeat(".", rnd.IntN(12))
			script[0], script[1] = script[0]+hole, script[1]+hole
		}
		script[0], script[1] = script[0]+"AAAA", script[1]+"AAAA"
		b := newBed(t, half, thr, Public, Public)
		b.playIn(int(seed%orders), script...)
		b.idle(echoTimeout)
		rows += checkNoRowOverAHole(t, b, script)
	}
	if rows < 200 {
		t.Fatalf("only %d rows", rows)
	}
}

func checkNoRowOverAHole(t *testing.T, b *bed, script []string) (rows int) {
	t.Helper()
	var holes uint64
	var edges [][2]int // the last send before each hole and the first after it
	for _, s := range script {
		prev := -1
		for k := range len(s) {
			if s[k] == '.' {
				continue
			}
			if prev >= 0 && k-prev >= holeTicks {
				holes++
				edges = append(edges, [2]int{prev, k})
			}
			prev = k
		}
	}
	if got := b.d.Counts().Gaps; got != holes {
		t.Errorf("%d gaps, the sends have %d holes: %q", got, holes, script)
	}
	for _, e := range b.events {
		row := e.ev.Row
		if e.ev.Kind != Closed {
			continue
		}
		rows++
		start, end := int(rel(row.StartTS)/500), int(rel(row.EndTS)/500)
		if slices.ContainsFunc(edges, func(h [2]int) bool { return start <= h[0] && h[1] <= end }) {
			t.Errorf("row %+v (ticks %d to %d) holds a hole: %q", row, start, end, script)
		}
	}
	return rows
}

// A hole and a restart: an outage carried over a restart of the probe (the stop itself is the
// restart rule's, brief M02A-R15) ends at a later hole like any other, at its last proven
// loss, with the first request after the hole in flight.
func TestHoleAfterARestart(t *testing.T) {
	b := openBed(t)
	b.restart(30 * time.Second) // the new start is at 50 s
	row := "UUUU" + rep(".", 20) + "TU" + rep("A", 6)
	b.play(row, row)
	b.idle(echoTimeout)
	b.want("C")
	wantRow(t, "stopped at the hole", b.events[0].ev.Row, Row{StartTS: at(0), EndTS: at(51_500), DurationMs: 51_500, DurationSrc: SrcBoot,
		Cause: CauseAllLost, LostUnsendable: 80 + 7, End: EndProbeStopped, Resumed: true})
	if c := b.d.Counts(); c.Gaps != 2 || c.Outages != 1 {
		t.Fatalf("counts %+v", c)
	}
}
