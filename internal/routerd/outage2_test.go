package routerd

import (
	"context"
	"encoding/json"
	"fmt"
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

// F4 (brief D10): the counts of the day are since the later of the day's start and the daemon's
// start. A wall clock that is set five days ahead drops nothing and names the daemon's start on
// the clock as it now stands; a midnight that really passes starts the counts again.
func TestOutagesTodaySince(t *testing.T) {
	w := newWatchBed(t, false)
	w.feed(result.LostUnsendable, 40) // from 10:00:00.6 to 10:00:20.1: one outage
	w.feed(result.Answered, 1)
	if got := w.today(); got != "outages 1 line_macro 1 line_micro 0 target_macro 1 target_micro 0 since 2026-11-20T10:00:00Z" {
		t.Fatalf("before the step: %s", got)
	}
	w.clk.StepWall(5*24*time.Hour + 9*time.Hour) // now 19:00 five days later; the daemon has run 20.6 s
	w.feed(result.Answered, 4)
	if got := w.today(); got != "outages 1 line_macro 1 line_micro 0 target_macro 1 target_micro 0 since 2026-11-25T19:00:00Z" {
		t.Fatalf("after the clock was set: %s", got)
	}
	w.clk.StepWall(-2 * time.Hour) // set back: nothing is dropped either
	w.feed(result.Answered, 4)
	if got := w.today(); !strings.HasPrefix(got, "outages 1 ") || !strings.HasSuffix(got, " since 2026-11-25T17:00:00Z") {
		t.Fatalf("after the clock was set back: %s", got)
	}
	// seven hours and a little on: midnight has passed (planted "the day never rolls" dies here)
	w.clk.Advance(7 * time.Hour)
	w.feed(result.Answered, 2)
	if got := w.today(); got != "outages 0 line_macro 0 line_micro 0 target_macro 0 target_micro 0 since 2026-11-26T00:00:00Z" {
		t.Fatalf("after midnight: %s", got)
	}
	w.feed(result.LostUnsendable, 40)
	w.feed(result.Answered, 1)
	if got := w.today(); !strings.HasPrefix(got, "outages 1 ") || !strings.HasSuffix(got, " since 2026-11-26T00:00:00Z") {
		t.Fatalf("the new day's outage: %s", got)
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
