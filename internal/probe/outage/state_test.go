package outage

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	tbclock "nmb/internal/testbed/clock"
)

// openBed is a bed with an outage open since its start: both targets unsendable for 20 s.
func openBed(t *testing.T) *bed {
	t.Helper()
	b := newBed(t, half, thr, Public, Public)
	b.play(rep("U", 40), rep("U", 40))
	b.want("O")
	return b
}

// restart is what a stop of the probe for d and a new start do: the state file is written by
// the old detector and read by the new one.
func (b *bed) restart(d time.Duration) []Event {
	b.t.Helper()
	e, ok := b.d.Entry()
	if !ok {
		b.t.Fatal("no open outage")
	}
	file := State{Outages: []Entry{e}}.Encode()
	b.idle(d)
	b.queue, b.events = nil, nil
	state, err := ParseState(file)
	if err != nil {
		b.t.Fatalf("state %s: %v", file, err)
	}
	b.d = b.detector(thr, Public, Public)
	return b.resume(state)
}

// resume gives the state to the bed's detector; the event, if any, as a list.
func (b *bed) resume(s State) []Event {
	ev, ok, _ := b.d.Resume(s)
	if !ok {
		return nil
	}
	return []Event{ev}
}

// at is a wall time ms after the bed's start.
func at(ms int64) int64 { return bedStart.UnixMilli() + ms }

// wantRow fails the test when the row is not exactly want.
func wantRow(t *testing.T, what string, got, want Row) {
	t.Helper()
	if got != want {
		t.Fatalf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

// T-M02-33 (M02A-R15, REQ-CL-0263, KF-0150): a line that is still down after a short stop
// carries its outage on; the duration is then measured on the boot clock.
func TestRestartCarriesOn(t *testing.T) {
	b := openBed(t)
	evs := b.restart(30 * time.Second) // the last loss was sent at 19.5 s; the new start is at 50 s
	if len(evs) != 1 || evs[0].Kind != Resumed {
		t.Fatalf("resume %+v", evs)
	}
	wantRow(t, "resumed", evs[0].Row, Row{StartTS: at(0), Cause: CauseAllLost, LostUnsendable: 80, Resumed: true})
	if cur, open := b.d.Open(); !open || cur != evs[0].Row {
		t.Fatalf("open %v %+v", open, cur)
	}
	// the answer is sent at 60 s; the first loss after the start only confirms, the 39 after it count
	b.play(rep("U", 20)+"A", rep("U", 21))
	b.want("C")
	wantRow(t, "closed", b.events[0].ev.Row, Row{StartTS: at(0), EndTS: at(60_000), DurationMs: 60_000, DurationSrc: SrcBoot,
		Cause: CauseAllLost, LostUnsendable: 80 + 39, Resumed: true})
	if c := b.d.Counts(); c.Outages != 1 {
		t.Fatalf("counts %+v", c)
	}
}

// T-M02-35 (M02A-R15, KF-0253, M02-F3): a line that answers after the stop was not down for
// the stop: the outage ends at its last proven loss, and the row says so.
func TestRestartAnswerEndsAtLastLoss(t *testing.T) {
	b := openBed(t)
	b.restart(30 * time.Second)
	b.play("UA", "UU") // both lost once more, then an answer: carried on and ended by it
	b.want("C")
	wantRow(t, "carried on", b.events[0].ev.Row, Row{StartTS: at(0), EndTS: at(50_500), DurationMs: 50_500, DurationSrc: SrcBoot,
		Cause: CauseAllLost, LostUnsendable: 81, Resumed: true})
	b = openBed(t) // one target lost again, the other answers before it was lost
	b.restart(30 * time.Second)
	b.play("UA", "AU")
	b.want("C")
	wantRow(t, "ended at the stop", b.events[0].ev.Row, Row{StartTS: at(0), EndTS: at(19_500), DurationMs: 19_500, DurationSrc: SrcBoot,
		Cause: CauseAllLost, LostUnsendable: 80, Resumed: true, End: EndProbeStopped})
	if _, open := b.d.Open(); open {
		t.Fatal("still open")
	}
}

// stoppedRow is the row of openBed's outage ended at its last proven loss.
func stoppedRow(src string) Row {
	return Row{StartTS: at(0), EndTS: at(19_500), DurationMs: 19_500, DurationSrc: src, Cause: CauseAllLost, LostUnsendable: 80,
		End: EndProbeStopped}
}

// M02A-R15: a stop longer than ResumeMax ends the outage at its last proven loss at once; a
// line that is still down opens a new one.
func TestRestartAfterALongStop(t *testing.T) {
	b := openBed(t)
	evs := b.restart(ResumeMax + time.Second)
	if len(evs) != 1 || evs[0].Kind != Closed {
		t.Fatalf("late start %+v", evs)
	}
	wantRow(t, "late start", evs[0].Row, stoppedRow(SrcBoot))
	b.play(rep("U", 31), rep("U", 31))
	b.want("O")
	wantRow(t, "new outage", b.events[0].ev.Row, Row{StartTS: at(141_000), Cause: CauseAllLost, LostUnsendable: 62})
}

// M02A-R15: another boot, or a boot that is not known, ends it the same way; without a boot
// the length is the wall clock's and says so.
func TestRestartInAnotherBoot(t *testing.T) {
	b := openBed(t)
	e, _ := b.d.Entry()
	b.clk.NewBoot(40 * time.Second)
	b.d = b.detector(thr, Public, Public)
	evs := b.resume(State{Outages: []Entry{e}})
	if len(evs) != 1 || evs[0].Kind != Closed {
		t.Fatalf("other boot %+v", evs)
	}
	wantRow(t, "other boot", evs[0].Row, stoppedRow(SrcBoot))

	b = &bed{t: t, clk: tbclock.New(bedStart, nil, tbclock.WithBootUnknown()), interval: half}
	b.origin = b.clk.Mono()
	b.d = b.detector(thr, Public, Public)
	b.play(rep("U", 40), rep("U", 40))
	e, _ = b.d.Entry()
	if e.Boot != "" || e.StartBootMs != 0 || e.LastBootMs != 0 {
		t.Fatalf("entry %+v", e)
	}
	b.d = b.detector(thr, Public, Public)
	evs = b.resume(State{Outages: []Entry{e}})
	if len(evs) != 1 || evs[0].Kind != Closed {
		t.Fatalf("boot unknown %+v", evs)
	}
	wantRow(t, "boot unknown", evs[0].Row, stoppedRow(SrcWall))
}

// M02A-R14 (round 2, F6): a state file gives at most one row, its newest entry's; the others
// are counted for the log and are no rows.
func TestRestartSeveralEntries(t *testing.T) {
	b := openBed(t)
	e, _ := b.d.Entry()
	old := e
	old.StartTS, old.LastTS = e.StartTS-90_000, e.StartTS-60_000
	old.StartBootMs, old.LastBootMs = e.StartBootMs-90_000, e.StartBootMs-60_000
	for _, order := range [][]Entry{{e, old, old}, {old, e, old}, {old, old, e}} {
		b.d = b.detector(thr, Public, Public)
		ev, ok, extra := b.d.Resume(State{Outages: order})
		if !ok || ev.Kind != Resumed || extra != 2 {
			t.Fatalf("event %+v, %v, %d entries beside it", ev, ok, extra)
		}
		wantRow(t, "the newest entry", ev.Row, Row{StartTS: e.StartTS, Cause: CauseAllLost, LostUnsendable: 80, Resumed: true})
	}
	if _, ok, extra := b.detector(thr, Public).Resume(State{}); ok || extra != 0 {
		t.Fatal("an event from an empty state")
	}
}

// Round 2, F5: an entry that claims more time than its counters can prove (a proven loss at
// least every gap bound, and one restart) keeps its last proven loss and starts as late as they
// allow: 9 losses are at most 9 x 1.5 s + 120 s, not the 13 hours a written file says.
func TestRestartEntryBoundedByItsCounters(t *testing.T) {
	b := newBed(t, half, thr, Public)
	b.clk.Advance(13 * time.Hour)
	boot, _ := b.clk.Boot()
	forged := Entry{StartTS: at(0), LastTS: at(13*3_600_000 - 1000), Boot: boot.Boot, StartBootMs: 0, LastBootMs: boot.Ms - 1000,
		Cause: CauseAllLost, LostTimeout: 9}
	b.d = b.detector(thr, Public)
	evs := b.resume(State{Outages: []Entry{forged}})
	const most = 9*1500 + 120_000
	if len(evs) != 1 || evs[0].Kind != Resumed || evs[0].Row.StartTS != forged.LastTS-most {
		t.Fatalf("resumed %+v", evs)
	}
	b.play("A") // the line answers: the row ends at the entry's last proven loss
	b.want("C")
	wantRow(t, "the bounded row", b.events[0].ev.Row, Row{StartTS: forged.LastTS - most, EndTS: forged.LastTS, DurationMs: most,
		DurationSrc: SrcBoot, Cause: CauseAllLost, LostTimeout: 9, End: EndProbeStopped, Resumed: true})
	// an entry whose counters cover its length is left as it is, also one without a boot
	honest := Entry{StartTS: 1000, LastTS: 601_000, Cause: CauseAllLost, LostUnsendable: 1200}
	if got := honest.capped(1500); got != honest {
		t.Fatalf("an honest entry was changed: %+v", got)
	}
	huge := Entry{StartTS: 0, LastTS: maxSafe, Cause: CauseAllLost, LostTimeout: maxSafe}
	if got := huge.capped(1500); got != huge {
		t.Fatalf("counters that bound nothing changed the entry: %+v", got)
	}
}

// T-M02-64 (M02A-R14): the state file's form and what is refused.
func TestStateFile(t *testing.T) {
	b := openBed(t)
	b.d.SetClock(ClockUnsynced)
	e, _ := b.d.Entry()
	file := State{Outages: []Entry{e}}.Encode()
	want := `{"format":1,"outages":[{"start_ts":` + itoa(bedStart.UnixMilli()) + `,"last_ts":` + itoa(bedStart.UnixMilli()+19_500) + `,"boot":"` + e.Boot +
		`","start_boot_ms":` + itoa(e.StartBootMs) + `,"last_boot_ms":` + itoa(e.StartBootMs+19_500) +
		`,"cause":"all_targets_lost","clock":"unsynced","lost_timeout":0,"lost_unsendable":80,"not_measured":0}]}` + "\n"
	if string(file) != want {
		t.Fatalf("file %s\nwant %s", file, want)
	}
	got, err := ParseState(file)
	if err != nil || !reflect.DeepEqual(got.Outages, []Entry{e}) {
		t.Fatalf("parsed %+v, %v", got, err)
	}
	if empty := (State{}).Encode(); string(empty) != `{"format":1,"outages":[]}`+"\n" {
		t.Fatalf("empty %s", empty)
	}
	if s, err := ParseState([]byte(`{"format":1,"outages":[],"later":true}`)); err != nil || len(s.Outages) != 0 {
		t.Fatalf("unknown member: %v", err)
	}
	for name, text := range badStates(want, e.Boot) {
		if s, err := ParseState([]byte(text)); err == nil {
			t.Errorf("%s: taken as %+v", name, s)
		}
	}
	// MaxEntries entries of this century fit the byte bound (times of 13 digits, counts of a year of loss)
	big := State{}
	for range MaxEntries {
		big.Outages = append(big.Outages, Entry{StartTS: 4102444800000, LastTS: 4102444800000, Boot: "0123abcd", StartBootMs: 31_536_000_000,
			LastBootMs: 31_536_000_000, Cause: CauseGatewayAnswers, Clock: ClockUnsynced, LostTimeout: 1_009_152_000, LostUnsendable: 1_009_152_000,
			NotMeasured: 1_009_152_000})
	}
	if n := len(big.Encode()); n > MaxStateBytes {
		t.Fatalf("%d entries take %d bytes", MaxEntries, n)
	}
	if _, err := ParseState(big.Encode()); err != nil {
		t.Fatal(err)
	}
}

// badStates are files ParseState must refuse: good, the file of one entry of boot, changed in
// one place each.
func badStates(good, boot string) map[string]string {
	change := func(old, repl string) string { return strings.Replace(good, old, repl, 1) }
	entry := `{"start_ts":1,"last_ts":1,"boot":"","start_boot_ms":0,"last_boot_ms":0,"cause":"all_targets_lost","lost_timeout":0,"lost_unsendable":0,"not_measured":0},`
	return map[string]string{
		"empty": "", "not json": "x", "array": "[]", "format 2": change(`"format":1`, `"format":2`),
		"no format": `{"outages":[]}`, "duplicate member": change(`"format":1`, `"format":1,"format":1`),
		"last before start": change(`"last_ts":`, `"last_ts":1,"x":`),
		"negative":          change(`"lost_timeout":0`, `"lost_timeout":-1`), "too large": change(`"lost_timeout":0`, `"lost_timeout":9007199254740992`),
		"cause": change(`all_targets_lost`, `the ISP`), "clock": change(`"unsynced"`, `"x"`),
		"boot length": change(boot, boot[:7]), "boot letters": change(boot, "ABCDEF12"),
		"boot ms without a boot": change(`"boot":"`+boot+`"`, `"boot":""`),
		"boot ms backwards":      change(`"last_boot_ms":`, `"last_boot_ms":-`),
		"too many":               `{"format":1,"outages":[` + strings.TrimSuffix(strings.Repeat(entry, MaxEntries+1), ",") + `]}`,
		"too long":               good + strings.Repeat(" ", MaxStateBytes),
		"float":                  change(`"lost_timeout":0`, `"lost_timeout":0.5`), "string": change(`"lost_timeout":0`, `"lost_timeout":"0"`),
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// FuzzState (M-02 6.2 FuzzOpenOutagesFile): the parser never panics, takes only files of the
// format within its bounds, and what it takes survives a round trip and a Resume.
func FuzzState(f *testing.F) {
	f.Add([]byte(`{"format":1,"outages":[]}`))
	f.Add([]byte(`{"format":1,"outages":[{"start_ts":1795514400000,"last_ts":1795514419500,"boot":"0123abcd","start_boot_ms":300000,"last_boot_ms":319500,"cause":"all_targets_lost","lost_timeout":0,"lost_unsendable":80,"not_measured":0}]}`))
	f.Add([]byte(`{"format":1,"outages":[{"start_ts":5,"last_ts":4}]}`))
	f.Add([]byte(`{"format":1,"outages":[{"cause":"internet_lost_gateway_answers","clock":"unsynced"}],"x":[1,{"y":null}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := ParseState(data)
		if err != nil {
			if !reflect.DeepEqual(s, State{}) {
				t.Fatalf("a refused file gave %+v", s)
			}
			return
		}
		if len(data) > MaxStateBytes || len(s.Outages) > MaxEntries || s.Format != StateFormat {
			t.Fatalf("out of bounds: %+v", s)
		}
		again, err := ParseState(s.Encode())
		if err != nil || len(again.Outages) != len(s.Outages) || len(s.Outages) > 0 && !reflect.DeepEqual(again.Outages, s.Outages) {
			t.Fatalf("round trip of %s: %+v, %v", data, again, err)
		}
		checkResume(t, s)
	})
}

// checkResume: a detector takes any state the parser took: at most one event, for the newest
// entry, ended at its last proven loss or carried on.
func checkResume(t *testing.T, s State) {
	clk := tbclock.New(bedStart, nil)
	boot, _ := clk.Boot()
	d := New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: time.Second, RefMono: clk.Mono(), RefBoot: boot, BootOK: true})
	ev, ok, extra := d.Resume(s)
	// one event and the other entries beside it, or none (no entry, or a newest one that proves
	// less than the threshold) and every entry refused
	if ok && extra != len(s.Outages)-1 || !ok && extra != len(s.Outages) {
		t.Fatalf("event %v with %d beside it for %d entries", ok, extra, len(s.Outages))
	}
	if !ok {
		return
	}
	row := ev.Row
	carried := ev.Kind == Resumed && row.EndTS == 0 && row.Resumed
	ended := ev.Kind == Closed && row.EndTS >= row.StartTS && row.DurationMs >= 0 && row.End == EndProbeStopped
	if !carried && !ended {
		t.Fatalf("event %+v", ev)
	}
	if b, err := json.Marshal(row); err != nil || bytes.ContainsAny(b, "\n\r") {
		t.Fatalf("row %s: %v", b, err)
	}
}
