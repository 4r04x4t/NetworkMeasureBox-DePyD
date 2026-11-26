package outage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The differential proof of package M-02a-fix2: the decision (every event with its row, the
// line state and whether an outage is open after every tick) is that of int/2 at 8622d4b on
// every stream with no hole longer than the gap bound and no request that was not measured.
// testdata/decision-int2.txt holds one digest per stream: decisionDigests of this same file,
// run on 8622d4b and written out by a throw-away test. The same holds with unmeasured
// requests when every loss is a refused send (known at once, so nothing is known late). With
// timeouts and unmeasured requests the decision may differ, and only where an unmeasured
// request follows a timeout of its target within the echo timeout: that timeout is known
// after it, and no longer begins the run again.

// decisionScript is a line of 1 to 3 targets (the first sometimes a gateway) over 140 ticks:
// up, down or flaky for stretches; answers at once or (L) 1.4 s late. The seeds to 800 have no
// unmeasured request; the others have one in 30, to 1000 with refused sends as the only losses.
func decisionScript(seed uint64) (roles []Role, rows []string) {
	letters := []string{"AAAAAAAAAAAL", "TTTTTU", "ATTULA"}
	if seed > 800 && seed <= 1000 {
		letters = []string{"AAAAAAAAAAAL", "UUUUUU", "AUUULA"}
	}
	rnd := rand.New(rand.NewPCG(seed, 23)) // #nosec G404 -- a fixed-seed script, the same every run
	roles = make([]Role, 1+rnd.IntN(3))
	if len(roles) > 1 && rnd.IntN(4) == 0 {
		roles[0] = Gateway
	}
	raw := make([][]byte, len(roles))
	state, left := 0, 0
	for k := 0; k < 140; k++ {
		if left == 0 {
			state, left = rnd.IntN(3), 1+rnd.IntN(60)
		}
		left--
		for i := range raw {
			letter := letters[state][rnd.IntN(len(letters[state]))]
			if seed > 800 && rnd.IntN(30) == 0 {
				letter = 'N'
			}
			raw[i] = append(raw[i], letter)
		}
	}
	for i := range raw {
		rows = append(rows, string(raw[i])+rep("A", 6))
	}
	return roles, rows
}

// decisionDigest plays the script tick by tick and digests what the decision did.
func decisionDigest(t *testing.T, seed uint64) string {
	t.Helper()
	roles, rows := decisionScript(seed)
	b := newBed(t, half, thr, roles...)
	h := sha256.New()
	seen := 0
	note := func() {
		for ; seen < len(b.events); seen++ {
			e := b.events[seen]
			row := e.ev.Row
			fmt.Fprintf(h, "%d %d %d %d %s %s %s %d %d %d %v %v\n", e.ev.Kind, rel(row.StartTS), row.EndTS, row.DurationMs, row.DurationSrc,
				row.Cause, row.End, row.LostTimeout, row.LostUnsendable, row.NotMeasured, row.ClockStep, row.Resumed)
		}
		_, open := b.d.Open()
		fmt.Fprintf(h, "%v %s %v\n", b.now(), b.d.LineState(b.clk.Mono()), open)
	}
	for k := 0; k < len(rows[0]); k++ {
		tick := make([]string, len(rows))
		for i := range rows {
			tick[i] = rows[i][k : k+1]
		}
		b.playIn(int(seed%orders), tick...)
		note()
	}
	b.idle(echoTimeout)
	note()
	return hex.EncodeToString(h.Sum(nil)[:6])
}

const decisionStreams = 1400

// decisionDigests is the test data's text: a line "seed digest" for every stream.
func decisionDigests(t *testing.T) string {
	t.Helper()
	var sb strings.Builder
	for seed := uint64(1); seed <= decisionStreams; seed++ {
		fmt.Fprintf(&sb, "%d %s\n", seed, decisionDigest(t, seed))
	}
	return sb.String()
}

func TestDecisionIsThatOfInt2(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "decision-int2.txt"))
	if err != nil {
		t.Fatal(err)
	}
	then, now := strings.Split(string(want), "\n"), strings.Split(decisionDigests(t), "\n")
	if len(then) != decisionStreams+1 || len(now) != len(then) {
		t.Fatalf("%d digests of int/2, %d now, want %d", len(then)-1, len(now)-1, decisionStreams)
	}
	differ := 0
	for i := range then {
		if then[i] == now[i] {
			continue
		}
		differ++
		seed := uint64(i + 1) // #nosec G115 -- a line number
		if _, rows := decisionScript(seed); seed <= 1000 || !timeoutBeforeUnmeasured(rows) {
			t.Errorf("seed %d: the decision differs from int/2's: %q", seed, rows)
		}
	}
	t.Logf("%d of the 400 streams with timeouts and unmeasured requests differ from int/2; none of the other 1,000", differ)
}

// timeoutBeforeUnmeasured: a target has a timeout in the three ticks before a request that
// was not measured.
func timeoutBeforeUnmeasured(rows []string) bool {
	for _, r := range rows {
		for k := range r {
			if r[k] == 'N' && strings.Contains(r[max(k-3, 0):k], "T") {
				return true
			}
		}
	}
	return false
}
