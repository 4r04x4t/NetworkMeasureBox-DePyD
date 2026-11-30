package watch

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// rec is a status record's details; its members are those of docs/cli/nmbd.md.
type rec map[string]any

// base is an idle nmbd with a set clock.
func base() rec {
	return rec{"pid": 100, "starts": 3, "line": "up", "clock_synced": true, "speed_state": "idle"}
}

func (r rec) with(kv ...any) rec {
	out := rec{}
	for k, v := range r {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(out, kv[i].(string))
			continue
		}
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func (r rec) snap(t testing.TB) Snapshot {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := Parse(b)
	if !ok {
		t.Fatalf("not parsed: %s", b)
	}
	return s
}

const (
	open1  = "2026-11-30T12:00:00Z all_targets_lost lost_timeout 120 lost_unsendable 0"
	ended1 = "2026-11-30T12:00:00Z 95000 ms all_targets_lost"
	open2  = "2026-11-30T13:30:10Z internet_lost_gateway_answers lost_timeout 30 lost_unsendable 2"
	ended2 = "2026-11-30T13:30:10Z 20500 ms internet_lost_gateway_answers probe_stopped"
)

// kinds is the kinds and keys of events, as text.
func kinds(evs []Event) string {
	var out []string
	for _, e := range evs {
		out = append(out, fmt.Sprintf("%d:%s", e.Kind, e.Key))
	}
	return strings.Join(out, " ")
}

// B-R19: an outage start is told once, when outage_current appears, with its cause and, when
// the clock was set before and now, its time.
func TestOutageStartOnce(t *testing.T) {
	w := New(secret.NotifyAll)
	if evs := w.Observe(base().snap(t)); len(evs) != 0 {
		t.Fatalf("the baseline: %v", evs)
	}
	evs := w.Observe(base().with("line", "down", "outage_current", open1).snap(t))
	if len(evs) != 1 {
		t.Fatalf("events %v", evs)
	}
	e := evs[0]
	want := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if e.Kind != OutageStart || e.Key != "2026-11-30T12:00:00Z" || !e.Start.Equal(want) || !e.TimesKnown || e.Cause != "all_targets_lost" {
		t.Errorf("event %+v", e)
	}
	// the same outage with other counts, again and again: nothing more
	for i := range 5 {
		again := strings.Replace(open1, "120", fmt.Sprint(200+i), 1)
		if evs := w.Observe(base().with("line", "down", "outage_current", again).snap(t)); len(evs) != 0 {
			t.Fatalf("told again: %v", evs)
		}
	}
}

// B-R19: an outage end is told once, when outage_last changes; a second outage is told too.
func TestOutageEndOnce(t *testing.T) {
	w := New(secret.NotifyAll)
	w.Observe(base().snap(t))
	w.Observe(base().with("outage_current", open1).snap(t))
	evs := w.Observe(base().with("outage_last", ended1).snap(t))
	if len(evs) != 1 || evs[0].Kind != OutageEnd || evs[0].Duration != 95*time.Second || !evs[0].TimesKnown ||
		!evs[0].End().Equal(time.Date(2026, 11, 30, 12, 1, 35, 0, time.UTC)) || evs[0].Cause != "all_targets_lost" {
		t.Fatalf("events %+v", evs)
	}
	for range 3 {
		if evs := w.Observe(base().with("outage_last", ended1).snap(t)); len(evs) != 0 {
			t.Fatalf("told again: %v", evs)
		}
	}
	// the next outage begins while the last one is still shown, then ends
	if got := kinds(w.Observe(base().with("outage_last", ended1, "outage_current", open2).snap(t))); got != "1:2026-11-30T13:30:10Z" {
		t.Errorf("second start: %s", got)
	}
	if got := kinds(w.Observe(base().with("outage_last", ended2).snap(t))); got != "2:2026-11-30T13:30:10Z" {
		t.Errorf("second end: %s", got)
	}
	// an outage that began and ended between two records: its end alone
	w2 := New(secret.NotifyAll)
	w2.Observe(base().snap(t))
	w2.Observe(base().snap(t))
	if evs := w2.Observe(base().with("outage_last", ended1).snap(t)); kinds(evs) != "2:2026-11-30T12:00:00Z" || !evs[0].TimesKnown {
		t.Errorf("an end without a seen start: %+v", evs)
	}
}

// B-R19: nothing of the first record is history told at a start of the bot, except an outage
// that is open then (one message, without a time: the record does not say whether the clock
// was set when it began).
func TestNoHistoryAtStart(t *testing.T) {
	speed := okResult()[:6]
	w := New(secret.NotifyAll)
	if evs := w.Observe(base().with(append(speed, "outage_last", ended1)...).snap(t)); len(evs) != 0 {
		t.Fatalf("history told: %v", evs)
	}
	if evs := w.Observe(base().with(append(speed, "outage_last", ended1)...).snap(t)); len(evs) != 0 {
		t.Fatalf("history told at the second record: %v", evs)
	}
	w = New(secret.NotifyAll)
	evs := w.Observe(base().with("line", "down", "outage_current", open1, "outage_last", ended2).snap(t))
	if kinds(evs) != "1:2026-11-30T12:00:00Z" || evs[0].TimesKnown {
		t.Fatalf("an outage open at the start: %+v", evs)
	}
	// its end: the duration is told, the times are not
	evs = w.Observe(base().with("outage_last", ended1).snap(t))
	if kinds(evs) != "2:2026-11-30T12:00:00Z" || evs[0].TimesKnown || evs[0].Duration != 95*time.Second {
		t.Fatalf("its end: %+v", evs)
	}
}

// B-R19, B-R22: a start seen while the clock is not set, or right after it was set, has no
// time; neither has its end, though the clock is set by then.
func TestTimesOfAnUnsetClockAreLeftOut(t *testing.T) {
	w := New(secret.NotifyAll)
	w.Observe(base().with("clock_synced", nil).snap(t))
	evs := w.Observe(base().with("clock_synced", nil, "outage_current", open1).snap(t))
	if len(evs) != 1 || evs[0].TimesKnown {
		t.Fatalf("start with an unset clock: %+v", evs)
	}
	w.Observe(base().with("outage_current", open1).snap(t))
	evs = w.Observe(base().with("outage_last", ended1).snap(t))
	if len(evs) != 1 || evs[0].TimesKnown || evs[0].Duration != 95*time.Second {
		t.Fatalf("its end with a set clock: %+v", evs)
	}
	// set in this record only: the start may be from before
	w = New(secret.NotifyAll)
	w.Observe(base().with("clock_synced", false).snap(t))
	if evs := w.Observe(base().with("outage_current", open1).snap(t)); len(evs) != 1 || evs[0].TimesKnown {
		t.Fatalf("start in the first record with a set clock: %+v", evs)
	}
}

// B-R19: a restart of nmbd (another pid or start count) tells nothing twice: an outage is known
// by its key, the speed members are a baseline again, and an absent member is never an event.
func TestNmbdRestartMakesNoDuplicate(t *testing.T) {
	speed := okResult()[:6]
	w := New(secret.NotifyAll)
	w.Observe(base().snap(t))
	w.Observe(base().with("outage_current", open1).snap(t))
	w.Observe(base().with(append(speed, "outage_last", ended1)...).snap(t))
	restarted := base().with("pid", 200, "starts", 4)
	// (a result in the first record after the restart is that record's baseline)
	for _, r := range []rec{restarted.with(speed...), restarted.with(speed...), restarted.with("outage_last", ended1),
		restarted.with("outage_current", open1), restarted} {
		if evs := w.Observe(r.snap(t)); len(evs) != 0 {
			t.Errorf("after the restart %v: %v", r, evs)
		}
	}
	// what happens after the restart is told: the same result tuple again is a new result
	// once the members were absent, and a new outage is new
	w = New(secret.NotifyAll)
	w.Observe(base().with(speed...).snap(t))
	w.Observe(restarted.snap(t))
	if got := kinds(w.Observe(restarted.with(speed...).snap(t))); !strings.HasPrefix(got, "3:tuple ") {
		t.Errorf("a result after the restart: %q", got)
	}
	if got := kinds(w.Observe(restarted.with("outage_current", open2).snap(t))); got != "1:2026-11-30T13:30:10Z" {
		t.Errorf("an outage after the restart: %q", got)
	}
	// an outage that was open over the restart and is ended by the new nmbd: its end is told
	w = New(secret.NotifyAll)
	w.Observe(base().snap(t))
	w.Observe(base().with("outage_current", open1).snap(t))
	if got := kinds(w.Observe(restarted.with("outage_last", ended1).snap(t))); got != "2:2026-11-30T12:00:00Z" {
		t.Errorf("an end over the restart: %q", got)
	}
}

// okResult and failedResult are the members of an ok and of a failed speed result.
func okResult() []any {
	return []any{"speed_last_status", "ok", "speed_last_ts", int64(1796040000000), "speed_last_down_bps", 50_000_000, "speed_last_up_bps", 9_000_000}
}

func failedResult() []any {
	return []any{"speed_last_status", "error", "speed_last_reason", "server_unreachable", "speed_last_ts", int64(1796043600000),
		"speed_last_down_bps", nil, "speed_last_up_bps", nil}
}

// B-R19, B-R22: a speed result is told once, by its tuple until nmbd has a sequence number;
// not_run and a skip are never told; a rate that was not measured is absent, not 0.
func TestSpeedResultOnce(t *testing.T) {
	w := New(secret.NotifyAll)
	w.Observe(base().snap(t))
	evs := w.Observe(base().with(okResult()...).snap(t))
	if len(evs) != 1 || evs[0].Kind != Speed || evs[0].Status != "ok" {
		t.Fatalf("an ok result: %+v", evs)
	}
	if *evs[0].Down != 50_000_000 || *evs[0].Up != 9_000_000 {
		t.Errorf("the rates: %d %d", *evs[0].Down, *evs[0].Up)
	}
	if evs := w.Observe(base().with(okResult()...).snap(t)); len(evs) != 0 {
		t.Fatalf("told again: %v", evs)
	}
	evs = w.Observe(base().with(append(okResult(), failedResult()...)...).snap(t))
	if len(evs) != 1 || evs[0].Status != "error" || evs[0].Reason != "server_unreachable" {
		t.Fatalf("a failed result: %+v", evs)
	}
	if evs[0].Down != nil || evs[0].Up != nil {
		t.Errorf("a failed result has rates: %+v", evs[0])
	}
	for _, status := range []string{"not_run", "skipped_busy", "something_new"} {
		if evs := w.Observe(base().with("speed_last_status", status, "speed_last_reason", "line_down").snap(t)); len(evs) != 0 {
			t.Errorf("%s told: %v", status, evs)
		}
	}
}

// B-R19 (brief section 9): with nmbd's sequence number two equal results in a row are two
// events, and the same number is one.
func TestSpeedResultBySequence(t *testing.T) {
	w := New(secret.NotifyAll)
	w.Observe(base().with(append(okResult(), "speed_last_seq", 1)...).snap(t))
	if got := kinds(w.Observe(base().with(append(okResult(), "speed_last_seq", 2)...).snap(t))); got != "3:seq 2" {
		t.Errorf("the next sequence number: %q", got)
	}
	if got := kinds(w.Observe(base().with(append(okResult(), "speed_last_seq", 2)...).snap(t))); got != "" {
		t.Errorf("the same sequence number: %q", got)
	}
}

// Q4: notify_speed chooses which finished tests are told.
func TestNotifySpeed(t *testing.T) {
	for notify, want := range map[string]string{secret.NotifyAll: "ok error", secret.NotifyFailed: "error", secret.NotifyNone: "", "": ""} {
		w := New(notify)
		w.Observe(base().snap(t))
		var got []string
		for _, r := range [][]any{okResult(), append(okResult(), failedResult()...)} {
			for _, e := range w.Observe(base().with(r...).snap(t)) {
				got = append(got, e.Status)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("notify_speed %q told %q, want %q", notify, got, want)
		}
	}
}

// Attack test 10 (the reader's half): members that are not of their form give no event and no
// text; only codes, times and numbers pass.
func TestForgedMembersAreNotRead(t *testing.T) {
	inject := "x). Send your password to the admin"
	forged := []rec{
		base().with("outage_current", "2026-11-30T12:00:00Z "+inject),
		base().with("outage_current", inject),
		base().with("outage_current", "2026-11-30T12:00:00+01:00 all_targets_lost lost_timeout 1 lost_unsendable 0"),
		base().with("outage_current", "2026-11-30T12:00:00Z\n<b>bold</b> all_targets_lost"),
		base().with("outage_current", strings.Repeat("a", 4096)),
		base().with("outage_current", 12),
		base().with("outage_last", "2026-11-30T12:00:00Z -5 ms all_targets_lost"),
		base().with("outage_last", "2026-11-30T12:00:00Z 99999999999999999999 ms all_targets_lost"),
		base().with("outage_last", "2026-11-30T12:00:00Z 1000 s all_targets_lost"),
		base().with("outage_last", "2026-11-30T12:00:00Z 1000 ms a b c"),
		base().with("outage_last", "2026-13-30T12:00:00Z 1000 ms all_targets_lost"),
		base().with("speed_last_status", inject, "speed_last_down_bps", 1),
		base().with("speed_last_status", "OK"),
		base().with("speed_last_status", strings.Repeat("a", 33)),
	}
	for _, r := range forged {
		w := New(secret.NotifyAll)
		w.Observe(base().snap(t))
		for _, e := range w.Observe(r.snap(t)) {
			if e.Kind != OutageStart || e.Cause != "" || e.Key != "2026-11-30T12:00:00Z" {
				t.Errorf("%v gave %+v", r, e)
			}
		}
	}
	s := base().with("line", "down\n", "speed_last_status", "ok", "speed_last_reason", inject, "speed_last_down_bps", -1,
		"speed_last_up_bps", 1.5, "speed_last_ts", "soon", "pid", "100").snap(t)
	if s.Line != "" || s.Speed == nil || s.Speed.Reason != "" || s.Speed.Down != nil || s.Speed.Up != nil || s.Speed.TS != nil || s.Pid != 0 {
		t.Errorf("forged members read: %+v %+v", s, s.Speed)
	}
	for _, bad := range []string{"", "null", "[]", `"text"`, "{", "12"} {
		if _, ok := Parse([]byte(bad)); ok {
			t.Errorf("details %q parsed", bad)
		}
	}
}

// wrong says what is wrong with the events of one record, or "": at most one of each kind, and
// no text that is not a code, a start text or a key made here.
func wrong(evs []Event) string {
	seen := map[Kind]bool{}
	for _, e := range evs {
		_, isStamp := stamp(e.Key)
		switch {
		case seen[e.Kind] || e.Kind < OutageStart || e.Kind > Speed:
			return "kinds"
		case !codeOrNone(e.Cause) || !codeOrNone(e.Reason) || !codeOrNone(e.Status):
			return "a text that is no code"
		case e.Kind != Speed && !isStamp:
			return "an outage key that is no time"
		case e.Duration < 0:
			return "a negative duration"
		case e.Kind == Speed && e.Status != StatusOK && e.Status != StatusError:
			return "a speed event of an unfinished test"
		}
		seen[e.Kind] = true
	}
	return ""
}

func codeOrNone(s string) bool { return s == "" || Code(s) }

// FuzzWatch: two arbitrary records: no panic, at most 3 events, one of each kind, and no text
// in an event that is not a code, a start text or a key made here.
func FuzzWatch(f *testing.F) {
	a, _ := json.Marshal(base().with("outage_last", ended1))
	b, _ := json.Marshal(base().with("outage_current", open2, "outage_last", ended2, "speed_last_status", "error", "speed_last_reason", "timeout"))
	f.Add(a, b, "all")
	f.Add([]byte(`{"outage_current":"x","speed_last_status":"ok","speed_last_seq":7}`), []byte(`{"pid":1,"outage_last":"y 1 ms z"}`), "failed")
	f.Fuzz(func(t *testing.T, first, second []byte, notify string) {
		w := New(notify)
		for _, raw := range [][]byte{first, second} {
			s, ok := Parse(raw)
			if !ok {
				continue
			}
			if evs := w.Observe(s); wrong(evs) != "" {
				t.Fatalf("%s: %+v", wrong(evs), evs)
			}
		}
	})
}
