package outage

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/result"
)

// The differential of package M-02a-fix3 against pkg/M-02a-fix2 (db9fb94), whose decision
// followed the order in which outcomes became known. testdata/outages-fix2.txt holds the
// outages of 1,200 random lines as that code decided them (this same file's outagesText,
// written out there by a throw-away test). What must hold now, by the kind of line:
//
//   - seeds to 300, refused sends as the only losses, answers at once: the same outages.
//     Nothing is known late there, so the two orders are one.
//   - seeds to 600, timeouts as the only losses: no outage is gone. Every outage of before is
//     one now with the same start; an answer ends it at the same time. More outages may be
//     there now (those whose proof was complete only after the answer became known).
//   - seeds to 900, timeouts and refused sends, with unmeasured requests and stalls: no
//     outage is gone, and none starts later; one may start earlier now (15 s of loss whose
//     last timeouts became known after an unmeasured request were no outage before; now the
//     outage begins there and runs on through the unmeasured requests).
//   - seeds to 1,200, the same with answers that take 1.4 s: no outage is gone, but one may
//     also end earlier now (the first answer by send time ends it), so every outage of before
//     overlaps one now.

func differScript(seed uint64) (roles []Role, rows []string) {
	rnd := rand.New(rand.NewPCG(seed, 59)) // #nosec G404 -- a fixed-seed script, the same every run
	letters := [][]string{
		{"A", "U", "AUUA"},
		{"A", "T", "ATTA"},
		{"A", "TTTU", "UUUT", "ATUN", "N"},
		{"AAAL", "TTTU", "UUUT", "ATULN"},
	}[min((seed-1)/300, 3)]
	roles = make([]Role, 1+rnd.IntN(3))
	raw := make([][]byte, len(roles))
	for len(raw[0]) < 150 {
		set := letters[rnd.IntN(len(letters))]
		for range 1 + rnd.IntN(45) {
			for i := range raw {
				raw[i] = append(raw[i], set[rnd.IntN(len(set))])
			}
		}
		for range (seed / 600) * uint64(rnd.IntN(3)*rnd.IntN(4)) { // #nosec G115 -- 0 to 12 ticks of a stall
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

// playDiffer plays the rows with the bed's oldest means only (the same on both code bases):
// the timeouts that are due, then the tick's requests in the targets' order (order 0), or the
// tick's other outcomes, the timeouts and then the answers (1), or the answers and then the
// timeouts (2); a request that is answered is in flight until its answer is handed over.
func playDiffer(b *bed, order int, rows []string) {
	for k := 0; k < len(rows[0]); k++ {
		now := b.clk.Mono()
		if order == 0 {
			b.deliver()
		}
		for i, row := range rows {
			r := result.Result{Target: i, Outcome: result.Answered, TxMono: now, TxWallMs: b.clk.Wall().UnixMilli()}
			switch c := row[k]; {
			case c == 'L':
				b.queue = append(b.queue, queued{due: now.Add(echoTimeout - 100*time.Millisecond), r: r})
			case c == 'A' && order == 1:
				b.queue = append(b.queue, queued{due: now, r: r})
			case c == 'A' && order == 2:
				b.queue = append(b.queue, queued{due: now.Add(-time.Nanosecond), r: r})
			default:
				b.send(i, c)
			}
		}
		if order != 0 {
			b.deliver()
		}
		b.clk.Advance(b.interval)
	}
	b.idle(2 * echoTimeout)
}

type differRow struct {
	start, end int64
	stopped    bool
}

func differRows(t *testing.T, seed uint64) (rows []differRow) {
	t.Helper()
	roles, script := differScript(seed)
	b := newBed(t, half, thr, roles...)
	playDiffer(b, int(seed%3), script)
	for _, e := range b.events {
		if row := e.ev.Row; e.ev.Kind == Closed {
			rows = append(rows, differRow{rel(row.StartTS), rel(row.EndTS), row.End != ""})
		}
	}
	return rows
}

const differSeeds = 1200

// outagesText is the test data's text: for every seed a line "seed start end stopped ...".
func outagesText(t *testing.T) string {
	t.Helper()
	var sb strings.Builder
	for seed := uint64(1); seed <= differSeeds; seed++ {
		fmt.Fprintf(&sb, "%d", seed)
		for _, r := range differRows(t, seed) {
			fmt.Fprintf(&sb, " %d %d %v", r.start, r.end, r.stopped)
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func parseDiffer(t *testing.T, line string) (rows []differRow) {
	t.Helper()
	f := strings.Fields(line)
	for k := 1; k+2 < len(f); k += 3 {
		var r differRow
		if _, err := fmt.Sscan(f[k]+" "+f[k+1]+" "+f[k+2], &r.start, &r.end, &r.stopped); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		rows = append(rows, r)
	}
	return rows
}

func TestOutagesAgainstFix2(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "outages-fix2.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines, nowLines := strings.Split(string(data), "\n"), strings.Split(outagesText(t), "\n")
	if len(lines) != differSeeds+1 || len(nowLines) != len(lines) {
		t.Fatalf("%d lines of fix2, %d now, want %d", len(lines)-1, len(nowLines)-1, differSeeds)
	}
	var before, same, more [4]int
	for i, line := range lines[:differSeeds] {
		class := min(i/300, 3)
		then, now := parseDiffer(t, line), parseDiffer(t, nowLines[i])
		before[class] += len(then)
		more[class] += len(now) - len(then)
		for _, r := range then {
			switch kept, exact := differKept(r, now, class); {
			case !kept:
				_, script := differScript(uint64(i + 1)) // #nosec G115 -- a line number
				t.Errorf("seed %d: the outage %+v of fix2 is gone or changed beyond its class; now %+v: %q", i+1, r, now, script)
			case exact:
				same[class]++
			}
		}
		if class == 0 && len(now) != len(then) {
			t.Errorf("seed %d: %d outages, fix2 had %d", i+1, len(now), len(then))
		}
	}
	t.Logf("outages of fix2 by class %v; unchanged now %v; outages more now %v", before, same, more)
}

// differKept: the outage of before is there now, as its class of lines requires; exact: with
// the same start, end and kind of end.
func differKept(r differRow, now []differRow, class int) (kept, exact bool) {
	for _, n := range now {
		switch {
		case n == r:
			return true, true
		case class == 0:
		case class == 1 && n.start == r.start && (r.stopped || n.end == r.end):
			kept = true
		case class == 2 && n.start <= r.start && r.start <= n.end:
			kept = true
		case class == 3 && n.start <= r.end && r.start <= n.end:
			kept = true
		}
	}
	return kept, false
}
