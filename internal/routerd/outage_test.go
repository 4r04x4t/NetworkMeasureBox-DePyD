package routerd

import (
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// M02A-R2, R16-R21 (T-M02-03, T-M02-41; KF-0025, REQ-CL-0223, REQ-TS-0041): a daemon whose
// every ping is refused by the network (no route) opens an outage after 15 s, dated at the
// first refused ping; the log, the status, the state file and --outages show it; the first
// answer ends it, and the row goes to the list file on the stick.
func TestDaemonRecordsOutage(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	done := b.begin()
	b.run(14 * time.Second)
	if strings.Contains(b.out.String(), "outage_start") {
		t.Fatalf("an outage before the threshold: %s", b.out.String())
	}
	if line := b.record().details()["line"]; line != outage.LineLosing && line != outage.LineUnknown {
		t.Fatalf("line %v before the threshold", line)
	}
	b.run(2 * time.Second)
	b.checkOpen()
	b.run(4 * time.Second) // to 20 s, its round sent: the first answered ping is the one of 20.5 s
	b.line.Store(lineAnswers)
	b.run(time.Second)
	b.checkEnded()
	b.stopOK(done)
	if got := b.tree(); strings.Contains(strings.Join(got, " "), "outage") {
		t.Fatalf("an outage file in the run folder: %v", got)
	}
}

// FIX-eperm (owner decision 2026-11-28, KF-0510): every send refused by the router itself
// (EPERM, a local nft output drop) is lost unsendable like no route: no probe_not_measuring, the
// outage opens after the same 15 s with every loss unsendable, and the first answer ends it.
func TestDaemonLocalRefusalOpensOutage(t *testing.T) {
	b := newOutageBed(t, lineRefusedLocally, true)
	done := b.begin()
	b.run(14 * time.Second)
	if strings.Contains(b.out.String(), "outage_start") {
		t.Fatalf("an outage before the threshold: %s", b.out.String())
	}
	b.run(2 * time.Second)
	b.checkOpen()
	if d := b.record().details(); d["probe"] == stateNotMeasuring || d["probe_send_error"] != "eperm" {
		t.Fatalf("details %v", d)
	}
	b.run(4 * time.Second)
	b.line.Store(lineAnswers)
	b.run(time.Second)
	b.checkEnded()
	b.stopOK(done)
	if strings.Contains(b.out.String(), "probe_not_measuring") {
		t.Fatalf("a local refusal read as not measuring: %s", b.out.String())
	}
}

// checkOpen: the outage of TestDaemonRecordsOutage while it is open.
func (b *outageBed) checkOpen() {
	t, start := b.t, testStart().UnixMilli()
	t.Helper()
	line := b.event("outage_start", 1)
	wantValues(t, "outage_start", line, map[string]any{"level": levelCrit})
	wantValues(t, "outage_start", values(t, line), map[string]any{"start_ts": start, "cause": outage.CauseAllLost, "lost_timeout": 0,
		"lost_unsendable": 2 * 31})
	d := b.details(outage.LineDown)
	wantValues(t, "details", d, map[string]any{"outage_store": "usb", "outage_last": nil, "outage_write_errors": nil,
		"outages_today": "outages 1 line_macro 0 line_micro 0 target_macro 0 target_micro 0 since 2026-11-20T10:00:00Z"})
	if cur, _ := d["outage_current"].(string); !strings.HasPrefix(cur, "2026-11-20T10:00:00Z all_targets_lost lost_timeout 0 lost_unsendable ") {
		t.Fatalf("outage_current %q", cur)
	}
	b.eventually("the state file holds the outage", func() bool {
		data, err := os.ReadFile(filepath.Join(b.data, outage.StateName)) // #nosec G304 -- the test's folder
		return err == nil && strings.Contains(string(data), `"start_ts"`)
	})
	s := b.state()
	if len(s.Outages) != 1 {
		t.Fatalf("state %+v", s)
	}
	if e := s.Outages[0]; e.StartTS != start || e.Boot != bootOf(1) || e.Clock != outage.ClockUnsynced {
		t.Fatalf("state %+v", e)
	}
	code, rows, errOut := b.outages()
	if code != ExitOK || errOut != "" || len(rows) != 1 {
		t.Fatalf("--outages while open: exit %d, %v, stderr %q", code, rows, errOut)
	}
	wantValues(t, "the open row", rows[0], map[string]any{"start_ts": start, "end_ts": nil, "id": nil, "cause": outage.CauseAllLost,
		"clock": outage.ClockUnsynced})
}

// checkEnded: the same outage after the first answer, sent 20.5 s after the start.
func (b *outageBed) checkEnded() {
	t, start := b.t, testStart().UnixMilli()
	t.Helper()
	wantValues(t, "outage_end", values(t, b.event("outage_end", 1)), map[string]any{"start_ts": start, "duration_ms": 20_500,
		"end_ts": start + 20_500, "duration_src": outage.SrcMono, "end": nil})
	code, rows, errOut := b.outages()
	if code != ExitOK || errOut != "" || len(rows) != 1 {
		t.Fatalf("--outages after the end: exit %d, %v, stderr %q", code, rows, errOut)
	}
	wantValues(t, "the ended row", rows[0], map[string]any{"id": 1, "end_ts": start + 20_500, "lost_unsendable": 2 * 41, "lost_timeout": 0})
	want := outage.ListHeader + "\n" + `{"start_ts":1795168800123,"end_ts":1795168820623,"duration_ms":20500,"duration_src":"mono","cause":"all_targets_lost","lost_timeout":0,"lost_unsendable":82,"clock":"unsynced"}` + "\n"
	if got := b.listFile(`"end_ts"`); got != want {
		t.Fatalf("list file:\n%swant:\n%s", got, want)
	}
	b.eventually("the state file is empty again", func() bool { return len(b.state().Outages) == 0 })
	// The record that the outage's end publishes at once may be from between the two targets'
	// answers of that round (the loop and the engine are two goroutines); the one of the third
	// tick after it has both.
	b.run(3 * TickPeriod)
	d := b.details(outage.LineUp)
	wantValues(t, "details", d, map[string]any{"outage_current": nil, "outage_last": "2026-11-20T10:00:00Z 20500 ms all_targets_lost",
		"outages_today": "outages 1 line_macro 1 line_micro 0 target_macro 2 target_micro 0 since 2026-11-20T10:00:00Z"})
}

// M02A-R14, R15 (T-M02-33; REQ-CL-0263, KF-0150): an outage that is open when nmbd stops is in
// the state file with its last proven loss; a start in the same boot within 120 s carries it
// on while the line is still down, and its duration is then on the boot clock.
func TestOutageSurvivesRestart(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	done := b.begin()
	start := testStart().UnixMilli()
	b.run(20 * time.Second)
	b.event("outage_start", 1)
	b.stopOK(done)
	s := b.state()
	if len(s.Outages) != 1 {
		t.Fatalf("state at the stop %+v", s)
	}
	if e := s.Outages[0]; e.StartTS != start || e.LastTS < start+19_000 || e.LastBootMs-e.StartBootMs != e.LastTS-start {
		t.Fatalf("state at the stop %+v", e)
	}
	b.clk.Advance(30 * time.Second)
	done = b.again()
	wantValues(t, "outage_resumed", values(t, b.event("outage_resumed", 1)), map[string]any{"start_ts": start})
	b.run(5 * time.Second)
	code, rows, _ := b.outages()
	if code != ExitOK || len(rows) != 1 {
		t.Fatalf("--outages after the restart: %v", rows)
	}
	wantValues(t, "the carried row", rows[0], map[string]any{"end_ts": nil, "resumed": true})
	b.line.Store(lineAnswers)
	b.run(time.Second)
	v := values(t, b.event("outage_end", 1))
	// the stop took some fake time; the whole of it, the 30 s and the 5 s are in the duration
	wantValues(t, "outage_end", v, map[string]any{"duration_src": outage.SrcBoot, "end": nil, "end_ts": start + num(v["duration_ms"])})
	if ms := num(v["duration_ms"]); ms < 55_000 || ms > 58_000 {
		t.Fatalf("outage_end %v", v)
	}
	b.listFile(`"duration_src":"boottime"`, `"resumed":true`)
	b.stopOK(done)
}

// M02A-R15 (T-M02-35; KF-0253, M02-F3): a line that answers after the restart, and a restart
// later than 120 s, end the outage at its last proven loss: the stop is not outage time.
func TestOutageEndsAtTheStop(t *testing.T) {
	for name, pause := range map[string]time.Duration{"the line answers": 30 * time.Second, "a long stop": outage.ResumeMax + time.Second} {
		t.Run(name, func(t *testing.T) {
			b := newOutageBed(t, lineNoRoute, true)
			done := b.begin()
			b.run(20 * time.Second)
			b.event("outage_start", 1)
			b.stopOK(done)
			last := b.state().Outages[0].LastTS
			b.clk.Advance(pause)
			if pause < outage.ResumeMax {
				b.line.Store(lineAnswers)
			}
			done = b.again()
			b.run(time.Second)
			wantValues(t, "outage_end", values(t, b.event("outage_end", 1)), map[string]any{"end": outage.EndProbeStopped, "end_ts": last,
				"duration_src": outage.SrcBoot, "duration_ms": last - testStart().UnixMilli()})
			b.eventually("the state file is empty", func() bool { return len(b.state().Outages) == 0 })
			b.stopOK(done)
		})
	}
}

// M02A-R14: without the stick the outage is in memory only, the status says so, nothing is
// written anywhere, and a restart knows nothing of it. A state file that is not of its form is
// refused with one line and replaced at the next change.
func TestOutageWithoutStickAndBadState(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, false)
	done := b.begin()
	b.run(16 * time.Second)
	b.event("outage_start", 1)
	wantValues(t, "details", b.details(outage.LineDown), map[string]any{"outage_store": "memory", "outage_write_errors": nil})
	b.stopOK(done)
	if _, err := os.Stat(b.data); !os.IsNotExist(err) {
		t.Fatalf("the stick's folder was made: %v", err)
	}
	if got := strings.Join(b.tree(), " "); strings.Contains(got, "outage") {
		t.Fatalf("an outage file in the run folder: %v", got)
	}
	// the stick comes with a state file that is no state file
	mkdirMode(t, b.data, 0o700)
	writeFile(t, filepath.Join(b.data, outage.StateName), `{"format":1,"outages":[{"start_ts":-1}]}`, 0o600)
	done = b.again()
	wantValues(t, "outage_state_refused", values(t, b.event("outage_state_refused", 1)), map[string]any{"reason": string(statefile.ReasonBadJSON)})
	if strings.Contains(b.out.String(), "outage_resumed") {
		t.Fatal("resumed from a refused file")
	}
	b.run(16 * time.Second)
	b.event("outage_start", 1)
	b.eventually("the state file is the daemon's own", func() bool {
		s, err := outage.ParseState(readFile(t, filepath.Join(b.data, outage.StateName)))
		return err == nil && len(s.Outages) == 1
	})
	b.stopOK(done)
}

// M02A-R17, R19: a write to the stick that fails is counted and shown; the outage is still in
// memory and in the log.
func TestOutageWriteErrors(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	// a folder where the state file belongs: the atomic replace fails
	mkdirMode(t, filepath.Join(b.data, outage.StateName), 0o700)
	done := b.begin()
	if v := values(t, b.event("outage_state_refused", 1)); v["reason"] == "" {
		t.Fatalf("outage_state_refused %v", v)
	}
	b.run(16 * time.Second)
	b.event("outage_start", 1)
	// the recorder counts the failure on its own goroutine, in real time (the write syncs), and
	// the record is renewed every third tick: one of the next renewals shows it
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
	wantValues(t, "details", d, map[string]any{"line": outage.LineDown, "outage_store": "usb"})
	b.stopOK(done)
}

// M02A-R11 (T-M02-13; KF-0052): the wall clock steps three hours during an outage; the row's
// length is the monotonic one and it says that the clock stepped.
func TestOutageClockStep(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	done := b.begin()
	b.run(18 * time.Second)
	b.event("outage_start", 1)
	b.clk.StepWall(3 * time.Hour)
	b.run(2 * time.Second)
	b.line.Store(lineAnswers)
	b.run(time.Second)
	wantValues(t, "outage_end", values(t, b.event("outage_end", 1)), map[string]any{"duration_ms": 20_500, "end_ts": testStart().UnixMilli() + 20_500})
	_, rows, _ := b.outages()
	if len(rows) != 1 {
		t.Fatalf("rows %v", rows)
	}
	wantValues(t, "the row", rows[0], map[string]any{"clock_step": true, "duration_src": outage.SrcMono})
	b.stopOK(done)
}

// M02A-R20: probe.outages is the root component's only, and the client says when there is no
// daemon.
func TestOutagesOnlyForRoot(t *testing.T) {
	b := newOutageBed(t, lineAnswers, false)
	if code, rows, errOut := b.outages(); code != ExitFailure || rows != nil || !strings.HasPrefix(errOut, "nmbd: "+codeOutagesUnreachable) {
		t.Fatalf("without a daemon: exit %d, %v, %q", code, rows, errOut)
	}
	d := b.deps()
	d.Probe = b.cfg
	d.Peers = PeerTable{b.uid: Component}
	done := b.launch(d)
	b.waitCount(`"event":"probe_start"`, 1)
	if code, rows, errOut := b.outages(); code != ExitFailure || rows != nil || !strings.Contains(errOut, "refused") {
		t.Fatalf("not root: exit %d, %v, %q", code, rows, errOut)
	}
	b.e = <-b.eng
	b.stopOK(done)
}

// M02A-R18, R20: the list in memory keeps the newest MaxOutageRows rows, and the pages give
// them oldest first, the open outage on the last page only.
func TestOutagePages(t *testing.T) {
	b := newOutageBed(t, lineAnswers, false)
	dm := &daemon{clock: b.clk}
	ow := dm.newOutage(&ProbeConfig{Targets: []netip.Addr{probeA}, Interval: 500 * time.Millisecond, Outage: OutageConfig{Threshold: time.Second}})
	tx := b.clk.Mono()
	feed := func(o result.Outcome, n int) {
		for range n {
			tx = tx.Add(500 * time.Millisecond)
			ow.feed(result.Result{Outcome: o, TxMono: tx, TxWallMs: testStart().UnixMilli()})
		}
	}
	for range MaxOutageRows + 6 {
		feed(result.LostUnsendable, 3)
		feed(result.Answered, 1)
		for len(ow.jobs) > 0 {
			<-ow.jobs // the recorder's part
		}
	}
	feed(result.LostUnsendable, 3)
	// ids 1 to 6 fell out of the list; the first page is 7 to 56, the last 57 to 70 and the open one
	checkPage(t, "first page", ow.page(0, 50), 7, 56, true, false)
	checkPage(t, "last page", ow.page(56, 50), 57, MaxOutageRows+6, false, true)
	if got := len(ow.pending); got != outagePending {
		t.Fatalf("%d lines wait for a loop that never came, bound %d", got, outagePending)
	}
	// S-02 P4: the reader handed out gives the open outage the id it keeps when it closes, and
	// refuses arguments out of range with an empty page.
	rp := ow.readPage(56, 50)
	if rp.Open == nil || rp.Open.ID != MaxOutageRows+7 || ow.page(56, 50).Open.ID != 0 {
		t.Fatalf("reader's open outage: %+v", rp.Open)
	}
	if p := ow.readPage(-1, 1); len(p.Rows) != 0 || p.Open != nil {
		t.Fatalf("after -1: %+v", p)
	}
	if p := ow.readPage(0, MaxOutageRows+1); len(p.Rows) != 0 || p.Open != nil {
		t.Fatalf("limit too big: %+v", p)
	}
	feed(result.Answered, 1)
	if last := ow.readPage(MaxOutageRows+6, 1); len(last.Rows) != 1 || last.Rows[0].ID != MaxOutageRows+7 {
		t.Fatalf("the closed outage kept another id: %+v", last.Rows)
	}
}

// checkPage: the page holds the rows first to last in order, and says more and open as wanted.
func checkPage(t *testing.T, what string, p OutagePage, first, last int64, more, open bool) {
	t.Helper()
	if int64(len(p.Rows)) != last-first+1 || p.More != more || (p.Open != nil) != open || p.Store != "memory" {
		t.Fatalf("%s: %d rows, more %v, open %v, store %s", what, len(p.Rows), p.More, p.Open, p.Store)
	}
	for i, row := range p.Rows {
		if row.ID != first+int64(i) || row.EndTS == 0 {
			t.Fatalf("%s: row %d is %+v", what, i, row)
		}
	}
	if open && p.Open.EndTS != 0 {
		t.Fatalf("%s: the open outage has an end: %+v", what, p.Open)
	}
}

// M02A-R14 (D6): a recorder that is behind writes the state as it stands when it comes to it,
// and the state writes that wait fold into one job: an hour of an open outage with no recorder
// leaves one job, and that job writes the last proven loss of the hour's end.
func TestOutageStateIsCurrentWhenWritten(t *testing.T) {
	b := newOutageBed(t, lineAnswers, true)
	dm := &daemon{clock: b.clk}
	cfg := *b.cfg
	cfg.Targets, cfg.Outage.Threshold = []netip.Addr{probeA}, time.Second
	ow := dm.newOutage(&cfg)
	tx := b.clk.Mono()
	for range 7200 { // an hour at 500 ms
		tx = tx.Add(500 * time.Millisecond)
		ow.feed(result.Result{Outcome: result.LostUnsendable, TxMono: tx, TxWallMs: testStart().UnixMilli() + tx.Sub(b.clk.Mono()).Milliseconds()})
	}
	if n := len(ow.jobs); n != 1 || ow.failed != 0 {
		t.Fatalf("%d jobs wait, %d failed", n, ow.failed)
	}
	ow.write(<-ow.jobs)
	s := b.state()
	if len(s.Outages) != 1 || s.Outages[0].LastTS != testStart().UnixMilli()+3_600_000 || s.Outages[0].LostUnsendable != 7200 {
		t.Fatalf("state %+v", s)
	}
	// the next minute needs a job of its own again
	for range 121 {
		tx = tx.Add(500 * time.Millisecond)
		ow.feed(result.Result{Outcome: result.LostUnsendable, TxMono: tx, TxWallMs: testStart().UnixMilli()})
	}
	if n := len(ow.jobs); n != 1 {
		t.Fatalf("%d jobs wait after the write", n)
	}
}

// M02A-R22, memory (the method of TestProbeHeapFlat): the daemon with four targets and no
// route, so an outage is open and its state is written to the stick every minute: the heap
// after a forced GC is the same after 5 and after 25 simulated minutes.
func TestOutageHeapFlat(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector adds its own allocations")
	}
	routerLimits(t, math.MaxInt64)
	b := newOutageBed(t, lineNoRoute, true)
	b.cfg.Targets = append(b.cfg.Targets, netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2"))
	b.limitFor, b.hung = manyRunsLimit, tier.RealDeadline(t, manyRunsLimit).Done()
	done := b.begin()
	// 5 and 20 minutes on the PC; 1 and 3 under emulation (qemu-mips-static and the arm runs take
	// many seconds of real time per bed minute, and the package must stay inside go test's bound)
	first, minutes := 5, 20
	if runtime.GOARCH != "amd64" {
		first, minutes = 1, 3
	}
	b.steps(time.Duration(first)*time.Minute, 250*time.Millisecond)
	b.event("outage_start", 1)
	atFirst := heapAfterGC()
	b.steps(time.Duration(minutes)*time.Minute, 250*time.Millisecond)
	atEnd := heapAfterGC()
	t.Logf("open outage in the daemon: heap after GC %d B at minute %d, %d B at minute %d", atFirst, first, atEnd, first+minutes)
	// (the fake records no request whose send it refuses: there is nothing to allow for)
	if grow := int64(atEnd) - int64(atFirst); grow > 64<<10 { // #nosec G115 -- heap byte counts of one test run
		t.Errorf("heap after GC grew by %d B", grow)
	}
	// the recorder writes on its own goroutine: the state of the last minutes comes in time
	b.eventually("the state file holds a loss of the last minutes", func() bool {
		data, _ := os.ReadFile(filepath.Join(b.data, outage.StateName)) // #nosec G304 -- the test's folder
		s, err := outage.ParseState(data)
		return err == nil && len(s.Outages) == 1 && s.Outages[0].LastTS >= testStart().UnixMilli()+int64(first+minutes-2)*60_000
	})
	b.stopOK(done)
}
