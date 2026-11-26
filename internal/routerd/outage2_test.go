package routerd

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
)

// The findings of the independent check of M-02a (round 2) in the daemon's wiring.

// watchBed is an outageWatch on the bed's clock with no daemon around it: results are fed by
// hand, one target every 500 ms.
type watchBed struct {
	*outageBed
	dm *daemon
	ow *outageWatch
}

func newWatchBed(t *testing.T, stick bool) *watchBed {
	t.Helper()
	b := newOutageBed(t, lineAnswers, stick)
	cfg := *b.cfg
	cfg.Targets = []netip.Addr{probeA}
	dm := &daemon{clock: b.clk}
	dm.outage = dm.newOutage(&cfg)
	return &watchBed{outageBed: b, dm: dm, ow: dm.outage}
}

// feed moves the clock by one interval n times and feeds one result of outcome o each time.
func (w *watchBed) feed(o result.Outcome, n int) {
	for range n {
		w.clk.Advance(500 * time.Millisecond)
		w.ow.feed(result.Result{Outcome: o, TxMono: w.clk.Mono(), TxWallMs: w.clk.Wall().UnixMilli()})
	}
}

// today is the status member outages_today.
func (w *watchBed) today() string {
	for _, m := range w.dm.outageMembers() {
		if m.Name == "outages_today" {
			return m.Value.(string)
		}
	}
	return ""
}

// oneOutage feeds 20 s of loss and an answer: one outage, counted.
func (w *watchBed) oneOutage() {
	w.feed(result.LostUnsendable, 40)
	w.feed(result.Answered, 2)
}

// wantToday fails the test unless outages_today counts n outages since the time given.
func (w *watchBed) wantToday(what string, n int, since string) {
	w.t.Helper()
	got := w.today()
	if !strings.HasPrefix(got, fmt.Sprintf("outages %d line_macro %d ", n, n)) || !strings.HasSuffix(got, " since "+since) {
		w.t.Fatalf("%s: %s, want %d outages since %s", what, got, n, since)
	}
}

// F4, R2-1 (brief D15): the counts of the day begin at the daemon's start and start again only
// when the midnight that was worked out at the period's begin has passed on the monotonic
// clock. A wall clock that is set, forward or back, by days or by milliseconds, drops nothing;
// it only moves where "since" (the period's begin on the clock as it now stands) is shown.
func TestOutagesTodayAndTheWallClock(t *testing.T) {
	w := newWatchBed(t, false) // 2026-11-20T10:00:00.123Z
	w.oneOutage()
	w.wantToday("at the start", 1, "2026-11-20T10:00:00Z")
	w.clk.StepWall(5*24*time.Hour + 9*time.Hour) // 19:00 five days later; the daemon has run 21 s
	w.feed(result.Answered, 4)
	w.wantToday("set forward", 1, "2026-11-25T19:00:00Z")
	w.clk.StepWall(-2 * time.Hour)
	w.oneOutage()
	w.wantToday("set back two hours", 2, "2026-11-25T17:00:00Z")
	for _, back := range []time.Duration{time.Second, 3 * time.Millisecond} {
		w.clk.StepWall(-back)
		w.feed(result.Answered, 4)
		w.wantToday("set back a little", 2, "2026-11-25T16:59:59Z") // 17:00:00.123 less 1 s, less 3 ms
	}
}

// R2-1: a real midnight starts the counts again, once: 14 hours after a start at 10:00 by the
// monotonic clock. After it, small steps back of the wall clock and 20,000 results stamped in
// whole milliseconds of the wall and nanoseconds of the monotonic clock, with jitter, start
// nothing again; the next midnight does, and two midnights in one stall are one new start.
func TestOutagesTodayRollsAtMidnightOnly(t *testing.T) {
	w := newWatchBed(t, false)
	w.oneOutage()
	w.clk.Advance(14*time.Hour - time.Minute) // 23:59:21
	w.feed(result.Answered, 10)
	w.wantToday("before midnight", 1, "2026-11-20T10:00:00Z")
	w.clk.Advance(time.Minute)
	w.feed(result.Answered, 1) // the first result after midnight begins the new period
	first := w.clk.Wall()
	if first.Day() != 21 || first.Hour() != 0 || first.Minute() != 0 {
		t.Fatalf("the first result after midnight at %v", first)
	}
	w.feed(result.Answered, 1)
	w.wantToday("after midnight", 0, first.Format(time.RFC3339))
	begin := w.ow.begin
	w.oneOutage()
	w.clk.StepWall(-time.Second)
	w.feed(result.Answered, 4)
	w.clk.StepWall(-3 * time.Millisecond)
	w.oneOutage()
	since := first.Add(-1003 * time.Millisecond).Format(time.RFC3339)
	w.wantToday("after steps back past nothing", 2, since)
	rnd := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a fixed-seed script, the same every run
	for i := range 20_000 {            // 2.8 hours
		w.clk.Advance(500*time.Millisecond + time.Duration(rnd.IntN(200_000)))
		o := result.Answered
		if i%2000 >= 1000 && i%2000 < 1040 {
			o = result.LostUnsendable // an outage every 1000 s
		}
		w.ow.feed(result.Result{Outcome: o, TxMono: w.clk.Mono(), TxWallMs: w.clk.Wall().UnixMilli()})
	}
	if w.ow.begin != begin {
		t.Fatal("the counts were started again without a midnight")
	}
	w.wantToday("20,000 results on", 12, since)
	// a result known late (sent before the period began) changes nothing
	w.ow.feed(result.Result{Outcome: result.Answered, TxMono: begin.Add(-time.Hour), TxWallMs: 0})
	if w.ow.begin != begin {
		t.Fatal("a late result moved the period")
	}
	// a stall over two midnights: one new period, from the first result after it
	w.clk.Advance(50 * time.Hour)
	w.feed(result.Answered, 1)
	at := w.clk.Wall().UTC().Format(time.RFC3339)
	w.wantToday("after two midnights", 0, at)
	w.oneOutage()
	w.wantToday("the new period's outage", 1, at)
	if left := w.ow.dayEnd.Sub(w.clk.Mono()); left <= 0 || left > 24*time.Hour {
		t.Fatalf("the next midnight is %v away", left)
	}
}

// F9, planted "gap bound 30 x the interval": the daemon's detector takes a hole of 5 s (ten
// rounds) in the results for a gap; the outage starts after it.
func TestOutageGapBoundOfTheDaemon(t *testing.T) {
	w := newWatchBed(t, false)
	w.feed(result.LostUnsendable, 20)
	w.clk.Advance(5 * time.Second)
	w.feed(result.LostUnsendable, 31)
	row, open := w.ow.det.Open()
	if !open || row.StartTS != testStart().UnixMilli()+15_500 || w.ow.det.Counts().Gaps != 1 {
		t.Fatalf("open %v, row %+v, counts %+v", open, row, w.ow.det.Counts())
	}
}

// F9, planted "the verb's range check removed": after_id and limit out of range are refused,
// unknown members too; the bounds themselves are served.
func TestOutageVerbArguments(t *testing.T) {
	w := newWatchBed(t, false)
	for _, args := range []string{`{"after_id":-1,"limit":5}`, `{"after_id":0,"limit":0}`, `{"after_id":0,"limit":-3}`,
		fmt.Sprintf(`{"after_id":0,"limit":%d}`, MaxOutageRows+1), `{"after_id":0,"limit":5,"x":1}`, `[]`} {
		res, err := w.ow.serve(context.Background(), &ipc.Request{Args: json.RawMessage(args)})
		if err == nil || ipc.CodeOf(err) != ipc.CodeInvalid {
			t.Errorf("%s: answered %v, %v", args, res, err)
		}
	}
	for _, args := range []string{``, `{}`, `{"after_id":9007199254740991,"limit":64}`, `{"after_id":0,"limit":1}`} {
		res, err := w.ow.serve(context.Background(), &ipc.Request{Args: json.RawMessage(args)})
		if p, ok := res.(OutagePage); err != nil || !ok || len(p.Rows) != 0 || p.More {
			t.Errorf("%s: answered %v, %v", args, res, err)
		}
	}
}

// forgedState is a state file of n entries of this boot, each claiming 30 days of wall time
// and the boot clock's span from startBoot to lastBoot.
func (b *outageBed) forgedState(n int, startBoot, lastBoot int64) string {
	boot, _ := b.clk.Boot()
	var es []string
	for i := range n {
		start := 1000 + int64(i)*40*86_400_000
		es = append(es, fmt.Sprintf(`{"start_ts":%d,"last_ts":%d,"boot":%q,"start_boot_ms":%d,"last_boot_ms":%d,"cause":"all_targets_lost","lost_timeout":9,"lost_unsendable":0,"not_measured":0}`,
			start, start+30*86_400_000, boot.Boot, startBoot, lastBoot))
	}
	return `{"format":1,"outages":[` + strings.Join(es, ",") + `]}`
}

// F6, F5 (brief section 5): a planted state file of 32 entries makes one row at most, the
// newest entry's, bounded by its own counters (9 losses: 133.5 s, not the hours and days it
// claims); the others are one log line and no rows, in memory or on the stick. Entries that
// prove no time at all make no row.
func TestOutagePlantedStateMakesOneRow(t *testing.T) {
	b := newOutageBed(t, lineAnswers, true)
	boot, _ := b.clk.Boot()
	writeFile(t, filepath.Join(b.data, outage.StateName), b.forgedState(outage.MaxEntries, 0, boot.Ms-1000), 0o600)
	done := b.begin()
	wantValues(t, "outage_state_refused", values(t, b.event("outage_state_refused", 1)), map[string]any{"reason": "extra_entries",
		"entries": outage.MaxEntries - 1})
	b.run(3 * time.Second)
	b.event("outage_end", 1)
	code, rows, _ := b.outages()
	if code != ExitOK || len(rows) != 1 || strings.Count(b.out.String(), `"event":"outage_end"`) != 1 {
		t.Fatalf("exit %d, rows %v", code, rows)
	}
	wantValues(t, "the one row", rows[0], map[string]any{"duration_ms": 9*1500 + 120_000, "end": outage.EndProbeStopped, "lost_timeout": 9,
		"resumed": true})
	b.eventually("the state file is empty", func() bool { return len(b.state().Outages) == 0 })
	b.stopOK(done)
	lists, _ := filepath.Glob(filepath.Join(b.data, "outages-*.txt"))
	if len(lists) != 1 || strings.Count(string(readFile(t, lists[0])), "\n") != 2 {
		t.Fatalf("list files %v", lists)
	}

	b = newOutageBed(t, lineAnswers, true)
	writeFile(t, filepath.Join(b.data, outage.StateName), b.forgedState(outage.MaxEntries, 0, 0), 0o600)
	done = b.begin()
	wantValues(t, "outage_state_refused", values(t, b.event("outage_state_refused", 1)), map[string]any{"entries": outage.MaxEntries})
	b.run(3 * time.Second)
	if _, rows, _ := b.outages(); len(rows) != 0 {
		t.Fatalf("rows from entries that prove no time: %v", rows)
	}
	b.stopOK(done)
	if lists, _ := filepath.Glob(filepath.Join(b.data, "outages-*.txt")); len(lists) != 0 {
		t.Fatalf("list files %v", lists)
	}
}

// F7: an outage that ends while the stick is gone is in memory only, and the status counts it.
func TestOutageRowWithoutStickIsCounted(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	done := b.begin()
	b.run(17 * time.Second)
	b.event("outage_start", 1)
	if err := os.Rename(b.data, b.data+".gone"); err != nil {
		t.Fatal(err)
	}
	b.line.Store(lineAnswers)
	b.run(2 * time.Second)
	b.event("outage_end", 1)
	var d map[string]any
	for num(d["outage_unwritten"]) < 1 {
		select {
		case <-b.deadline():
			t.Fatalf("no unwritten row in the record: %v", d)
		default:
		}
		b.run(3 * TickPeriod)
		d = b.record().details()
	}
	wantValues(t, "details", d, map[string]any{"outage_unwritten": 1, "outage_store": "memory", "outage_write_errors": nil})
	b.stopOK(done)
}

// Security (brief section 5): links at the two file names on the stick are not followed, and a
// FIFO at the state file's name does not hold the start; the failed writes are counted.
func TestOutageFilesFollowNoLink(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	victims := []string{filepath.Join(t.TempDir(), "state"), filepath.Join(t.TempDir(), "list")}
	for i, name := range []string{outage.StateName, "outages-202611.txt"} {
		writeFile(t, victims[i], "VICTIM", 0o600)
		if err := os.Symlink(victims[i], filepath.Join(b.data, name)); err != nil {
			t.Fatal(err)
		}
	}
	done := b.begin()
	b.run(17 * time.Second)
	b.event("outage_start", 1)
	b.line.Store(lineAnswers)
	b.run(2 * time.Second)
	b.event("outage_end", 1)
	var d map[string]any
	for num(d["outage_write_errors"]) < 1 {
		select {
		case <-b.deadline():
			t.Fatalf("no failed write in the record: %v", d)
		default:
		}
		b.run(3 * TickPeriod)
		d = b.record().details()
	}
	b.stopOK(done)
	for _, v := range victims {
		if got := string(readFile(t, v)); got != "VICTIM" {
			t.Fatalf("written through a link: %q", got)
		}
	}

	b = newOutageBed(t, lineNoRoute, true)
	if err := syscall.Mkfifo(filepath.Join(b.data, outage.StateName), 0o600); err != nil {
		t.Fatal(err)
	}
	done = b.begin()
	b.event("outage_state_refused", 1)
	b.run(2 * time.Second)
	b.stopOK(done)
}

// R2-2 (M02A-R5 in the daemon, with the real engine and its table of requests in flight): both
// targets time out from the start to 14.0 s, the requests of 14.5 s are answered after 1.2 s,
// and from 15.0 s the network refuses the sends. At 15.0 s the runs look 15 s long, but the
// requests of 14.5 s are in flight, and their answers end the runs: no outage, no row. (With
// the detector not asking the engine a row of 14,500 ms is recorded.)
func TestDaemonRequestInFlightProvesNothing(t *testing.T) {
	b := newOutageBed(t, lineSlowAnswer, false)
	done := b.begin()
	b.run(22 * time.Second)
	b.run(3 * TickPeriod)
	code, rows, _ := b.outages()
	if code != ExitOK || len(rows) != 0 || strings.Contains(b.out.String(), `"event":"outage_`) {
		t.Fatalf("exit %d, rows %v", code, rows)
	}
	snap := b.e.Stats().Snapshot()
	for _, tr := range snap.Targets {
		if tr.LostTimeout != 29 || tr.LostUnsendable != 6 || tr.Answered < 1 {
			t.Fatalf("the line was not what the test says: %+v", tr)
		}
	}
	wantValues(t, "details", b.details(outage.LineUp), map[string]any{
		"outages_today": "outages 0 line_macro 1 line_micro 1 target_macro 2 target_micro 2 since 2026-11-20T10:00:00Z"})
	b.stopOK(done)
}
