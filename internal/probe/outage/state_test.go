package outage

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"nmb/internal/ownaction/spans"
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
	return b.d.Resume(state)
}

// T-M02-33 (M02A-R15, REQ-CL-0263, KF-0150): a line that is still down after a short stop
// carries its outage on; the duration is then measured on the boot clock.
func TestRestartCarriesOn(t *testing.T) {
	b := openBed(t)
	evs := b.restart(30 * time.Second) // the last loss was sent at 19.5 s; the new start is at 50 s
	if len(evs) != 1 || evs[0].Kind != Resumed || rel(evs[0].Row.StartTS) != 0 || !evs[0].Row.Resumed || evs[0].Row.LostUnsendable != 80 {
		t.Fatalf("resume %+v", evs)
	}
	if cur, open := b.d.Open(); !open || cur.Cause != CauseAllLost {
		t.Fatalf("open %v %+v", open, cur)
	}
	// the answer is sent at 60 s; the first loss after the start only confirms, the 39 after it count
	b.play(rep("U", 20)+"A", rep("U", 21))
	b.want("C")
	row := b.events[0].ev.Row
	if rel(row.StartTS) != 0 || row.DurationMs != 60_000 || rel(row.EndTS) != 60_000 || row.DurationSrc != SrcBoot ||
		!row.Resumed || row.End != "" || row.ClockStep || row.LostUnsendable != 80+39 {
		t.Fatalf("row %+v", row)
	}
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
	if row := b.events[0].ev.Row; row.End != "" || row.DurationMs != 50_500 || !row.Resumed {
		t.Fatalf("row %+v", row)
	}
	b = openBed(t) // one target lost again, the other answers before it was lost
	b.restart(30 * time.Second)
	b.play("UA", "AU")
	b.want("C")
	row := b.events[0].ev.Row
	if rel(row.StartTS) != 0 || row.DurationMs != 19_500 || rel(row.EndTS) != 19_500 || row.DurationSrc != SrcBoot ||
		row.End != EndProbeStopped || !row.Resumed || row.LostUnsendable != 80 {
		t.Fatalf("row %+v", row)
	}
	if _, open := b.d.Open(); open {
		t.Fatal("still open")
	}
}

// M02A-R15: a stop longer than ResumeMax, another boot, or a boot that is not known end the
// outage at its last proven loss at once; a line that is still down opens a new one.
func TestRestartEndsAtOnce(t *testing.T) {
	b := openBed(t)
	evs := b.restart(ResumeMax + time.Second)
	if len(evs) != 1 || evs[0].Kind != Closed || evs[0].Row.End != EndProbeStopped || evs[0].Row.DurationMs != 19_500 ||
		evs[0].Row.DurationSrc != SrcBoot || evs[0].Row.Resumed {
		t.Fatalf("late start %+v", evs)
	}
	b.play(rep("U", 31), rep("U", 31))
	b.want("O")
	if row := b.events[0].ev.Row; rel(row.StartTS) != 141_000 || row.Resumed {
		t.Fatalf("new outage %+v", row)
	}

	b = openBed(t)
	e, _ := b.d.Entry()
	b.clk.NewBoot(40 * time.Second)
	b.d = b.detector(thr, Public, Public)
	if evs := b.d.Resume(State{Outages: []Entry{e}}); len(evs) != 1 || evs[0].Kind != Closed || evs[0].Row.DurationSrc != SrcBoot ||
		evs[0].Row.DurationMs != 19_500 || evs[0].Row.End != EndProbeStopped {
		t.Fatalf("other boot %+v", evs)
	}

	b = &bed{t: t, clk: tbclock.New(bedStart, nil, tbclock.WithBootUnknown()), interval: half}
	b.origin = b.clk.Mono()
	b.d = b.detector(thr, Public, Public)
	b.play(rep("U", 40), rep("U", 40))
	e, _ = b.d.Entry()
	if e.Boot != "" || e.StartBootMs != 0 || e.LastBootMs != 0 {
		t.Fatalf("entry %+v", e)
	}
	b.d = b.detector(thr, Public, Public)
	if evs := b.d.Resume(State{Outages: []Entry{e}}); len(evs) != 1 || evs[0].Kind != Closed || evs[0].Row.DurationSrc != SrcWall ||
		evs[0].Row.DurationMs != 19_500 || rel(evs[0].Row.EndTS) != 19_500 {
		t.Fatalf("boot unknown %+v", evs)
	}
}

// M02A-R14: of several entries only the newest can be carried on; the others end.
func TestRestartSeveralEntries(t *testing.T) {
	b := openBed(t)
	e, _ := b.d.Entry()
	old := e
	old.StartTS, old.LastTS = e.StartTS-90_000, e.StartTS-60_000
	old.StartBootMs, old.LastBootMs = e.StartBootMs-90_000, e.StartBootMs-60_000
	b.d = b.detector(thr, Public, Public)
	evs := b.d.Resume(State{Outages: []Entry{e, old}})
	if len(evs) != 2 || evs[0].Kind != Closed || evs[0].Row.StartTS != old.StartTS || evs[0].Row.DurationMs != 30_000 ||
		evs[1].Kind != Resumed || evs[1].Row.StartTS != e.StartTS {
		t.Fatalf("events %+v", evs)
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
	change := func(old, repl string) string { return strings.Replace(want, old, repl, 1) }
	many := `{"format":1,"outages":[` + strings.TrimSuffix(strings.Repeat(`{"start_ts":1,"last_ts":1,"boot":"","start_boot_ms":0,"last_boot_ms":0,"cause":"all_targets_lost","lost_timeout":0,"lost_unsendable":0,"not_measured":0},`, MaxEntries+1), ",") + `]}`
	for name, text := range map[string]string{
		"empty": "", "not json": "x", "array": "[]", "format 2": change(`"format":1`, `"format":2`),
		"no format": `{"outages":[]}`, "duplicate member": change(`"format":1`, `"format":1,"format":1`),
		"last before start": change(`"last_ts":`, `"last_ts":1,"x":`),
		"negative":          change(`"lost_timeout":0`, `"lost_timeout":-1`), "too large": change(`"lost_timeout":0`, `"lost_timeout":9007199254740992`),
		"cause": change(`all_targets_lost`, `the ISP`), "clock": change(`"unsynced"`, `"x"`),
		"boot length": change(e.Boot, e.Boot[:7]), "boot letters": change(e.Boot, "ABCDEF12"),
		"boot ms without a boot": change(`"boot":"`+e.Boot+`"`, `"boot":""`),
		"boot ms backwards":      change(`"last_boot_ms":`, `"last_boot_ms":-`),
		"too many":               many, "too long": want + strings.Repeat(" ", MaxStateBytes),
		"float": change(`"lost_timeout":0`, `"lost_timeout":0.5`), "string": change(`"lost_timeout":0`, `"lost_timeout":"0"`),
	} {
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
		clk := tbclock.New(bedStart, nil)
		boot, _ := clk.Boot()
		d := New(Config{Roles: []Role{Public}, Threshold: thr, MaxGap: time.Second, RefMono: clk.Mono(), RefBoot: boot, BootOK: true})
		evs := d.Resume(s)
		if len(evs) != len(s.Outages) {
			t.Fatalf("%d events for %d entries", len(evs), len(s.Outages))
		}
		for i, ev := range evs {
			row := ev.Row
			switch {
			case ev.Kind == Resumed && i == len(evs)-1:
				if row.EndTS != 0 || !row.Resumed {
					t.Fatalf("resumed row %+v", row)
				}
			case ev.Kind == Closed:
				if row.EndTS < row.StartTS || row.DurationMs < 0 || row.End != EndProbeStopped {
					t.Fatalf("closed row %+v", row)
				}
			default:
				t.Fatalf("event %d: %+v", i, ev)
			}
			if b, err := json.Marshal(row); err != nil || bytes.ContainsAny(b, "\n\r") {
				t.Fatalf("row %s: %v", b, err)
			}
		}
	})
}

// T-M02-51 .. -53 (M02A-R13, REQ-CL-0189, REQ-CL-0165, REQ-CL-0132, KF-0031, KF-0106): an
// outage against the box's own windows; the cases of tests/test_own_outages.py@ad3758c:50-76
// and tests/test_review_fixes.py@ad3758c:127-146.
func TestClassify(t *testing.T) {
	const s = 1000
	// one own window of 60 s with its grace: 5 s before, 120 s after
	own := []spans.Span{{Start: 1000*s - 5*s, End: 1060*s + 120*s}}
	for name, c := range map[string]struct {
		start, end int64
		windows    []spans.Span
		want       Class
	}{
		"no window: all of it is the line's":           {0, 300 * s, nil, Class{LineMs: 300 * s}},
		"inside the window and its grace: own":         {1010 * s, 1100 * s, own, Class{Own: true, OwnMs: 90 * s}},
		"10 minutes over a 60 s window: 415 s counted": {1000 * s, 1600 * s, own, Class{LineMs: 420 * s, OwnMs: 180 * s}},
		"began 40 s before the window: the line's":     {955 * s, 1100 * s, own, Class{LineMs: 40 * s, OwnMs: 105 * s}},
		"began in the window, 29.999 s left: own":      {1100 * s, 1180*s + 29_999, own, Class{Own: true, OwnMs: 80*s + 29_999}},
		"began in the window, 30 s left: the line's":   {1100 * s, 1210 * s, own, Class{LineMs: 30 * s, OwnMs: 80 * s}},
		"began at the window's last ms: in it":         {1180 * s, 1200 * s, own, Class{LineMs: 20 * s}},
		"end before start":                             {5, 4, own, Class{}},
	} {
		if got := Classify(c.start, c.end, c.windows); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
