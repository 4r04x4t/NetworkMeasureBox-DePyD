//go:build !router

package general

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func record(minute string, lines ...string) []byte {
	m := map[string]string{"probe_minute": minute}
	for i, l := range lines {
		m["probe_"+string(rune('1'+i))] = l
	}
	b, _ := json.Marshal(m)
	return b
}

func minuteAt(i int) string {
	return time.Date(2026, 12, 4, 10, i, 0, 0, time.UTC).Format(time.RFC3339)
}

// ALERTS: the newest minute of every target is summed; a line that is not of its form is left
// out; a record without a minute or without sent probes says nothing.
func TestParseFigures(t *testing.T) {
	f, ok := parseFigures(record(minuteAt(0), "192.0.2.1 sent 60 lost 6 rtt_us 1000/20000/30000/25000 jitter_us 5",
		"198.51.100.1 sent 60 lost 0 rtt_us 1000/40000/50000/45000", "x sent -1 lost 0", "evil sent 10 lost 99"))
	if !ok || f.sent != 120 || f.lost != 6 || f.lossPct() != 5 {
		t.Fatalf("%+v", f)
	}
	if ms, has := f.latencyMs(); !has || ms != 30 {
		t.Fatalf("latency %v %v", ms, has)
	}
	for _, bad := range [][]byte{record("", "192.0.2.1 sent 60 lost 0"), record("noon", "192.0.2.1 sent 60 lost 0"),
		record(minuteAt(0)), []byte("[]"), []byte(`{"probe_minute":` + strings.Repeat("1", 99) + `}`)} {
		if _, ok := parseFigures(bad); ok {
			t.Errorf("read %s", bad)
		}
	}
}

// ALERTS: raised after 3 bad minutes in a row, cleared after 5 good ones (under 80 % of the
// threshold); each minute is judged once; between the two levels nothing changes.
func TestQualityHysteresis(t *testing.T) {
	w := &qualityWatch{q: Quality{OnLoss: true, LossPct: 5, OnLatency: true, LatencyMs: 100}}
	var got []string
	feed := func(i int, lost int, rtt int) {
		line := "192.0.2.1 sent 100 lost " + itoa(lost) + " rtt_us 1/" + itoa(rtt*1000) + "/1/1"
		for _, n := range w.observe(record(minuteAt(i), line), time.Duration(i)*time.Minute) {
			got = append(got, n.key)
		}
		w.observe(record(minuteAt(i), line), time.Duration(i)*time.Minute) // the same minute again: nothing
	}
	for i := range 2 {
		feed(i, 10, 10)
	}
	if len(got) != 0 {
		t.Fatalf("raised after 2 minutes: %v", got)
	}
	feed(2, 10, 200)
	feed(3, 10, 200)
	feed(4, 10, 200)
	feed(5, 4, 200) // 4 % is under 5 but not under 4: no clear count
	for i := 6; i < 10; i++ {
		feed(i, 1, 20)
	}
	if strings.Join(got, ",") != "loss_high,latency_high" {
		t.Fatalf("before the 5th good minute: %v", got)
	}
	feed(10, 0, 20)
	if strings.Join(got, ",") != "loss_high,latency_high,loss_ok,latency_ok" {
		t.Fatalf("%v", got)
	}
}

// BOT-LIVE (Python's bot/alerts.py check_latency_and_jitter): jitter_us of the minute's lines is
// averaged and alerted on like the latency, under alert_on_latency, at
// telegram.alert_jitter_threshold_ms (default 30).
func TestQualityJitter(t *testing.T) {
	f, ok := parseFigures(record(minuteAt(0), "192.0.2.1 sent 60 lost 0 rtt_us 1/2/3/4 jitter_us 40000",
		"198.51.100.1 sent 60 lost 0 jitter_us 20000 rtt_us 1/2/3/4", "203.0.113.1 sent 60 lost 0 jitter_us -5"))
	if ms, has := f.jitterMs(); !ok || !has || ms != 30 {
		t.Fatalf("jitter %v %v", ms, has)
	}
	q := DefaultQuality()
	if q.JitterMs != 30 {
		t.Fatalf("default %v", q.JitterMs)
	}
	ApplyQuality(map[string]string{keyJitterMs: "50"}, &q)
	w := &qualityWatch{q: Quality{OnLatency: true, LatencyMs: 1000, JitterMs: q.JitterMs}}
	var got []string
	for i := range 9 {
		jit := 80000
		if i >= 3 {
			jit = 1000
		}
		line := "192.0.2.1 sent 100 lost 0 rtt_us 1/1000/1/1 jitter_us " + itoa(jit)
		for _, n := range w.observe(record(minuteAt(i), line), time.Duration(i)*time.Minute) {
			got = append(got, n.key+" "+n.value+" "+n.limit)
		}
	}
	if strings.Join(got, ",") != "jitter_high 80 50,jitter_ok 1 50" {
		t.Fatalf("%v", got)
	}
}

// ALERTS: at most 4 messages of a kind in any hour; a held-back message changes no state.
func TestQualityRateLimit(t *testing.T) {
	var a alarm
	sent := 0
	now := time.Duration(0)
	for cycle := range 6 {
		for range raiseMinutes {
			now += time.Minute
			if a.step(10, 5, true, now) != alarmNone {
				sent++
			}
		}
		for range clearMinutes {
			now += time.Minute
			if a.step(0, 5, true, now) != alarmNone {
				sent++
			}
		}
		_ = cycle
	}
	if sent != maxPerHour || a.raised {
		t.Fatalf("%d messages in %v, raised %v", sent, now, a.raised)
	}
	if a.step(0, 5, false, now) != alarmNone {
		t.Fatal("a minute without measurement changed something")
	}
}

// ALERTS: every language has the four texts with the placeholders of English; settings apply.
func TestQualityTextsAndSettings(t *testing.T) {
	var all map[string]map[string]string
	if err := json.Unmarshal(qualityTexts, &all); err != nil || len(all) != 11 {
		t.Fatalf("%d languages %v", len(all), err)
	}
	for lang, tx := range all {
		checkPlaceholders(t, lang, tx)
	}
	msg := qualityText(qualityTextsOf("de"), "Box", qualityNote{key: "loss_high", value: "7.5", limit: "5", label: "2026-12-04 10:03:00"})
	if !strings.Contains(msg, "Box") || !strings.Contains(msg, "7.5 %") {
		t.Fatal(msg)
	}
	q := DefaultQuality()
	if !q.OnLoss || q.LossPct != 5 || q.LatencyMs != 100 {
		t.Fatalf("defaults %+v", q)
	}
	ApplyQuality(map[string]string{keyOnLoss: "false", keyLatencyMs: "250", keyLossPct: "900"}, &q)
	if q.OnLoss || q.LatencyMs != 250 || q.LossPct != 5 {
		t.Fatalf("applied %+v", q)
	}
}

// checkPlaceholders: each of the four texts of one language holds every placeholder once.
func checkPlaceholders(t *testing.T, lang string, tx map[string]string) {
	t.Helper()
	for _, k := range []string{"loss_high", "loss_ok", "latency_high", "latency_ok", "jitter_high", "jitter_ok"} {
		for _, p := range []string{"{name}", "{value}", "{limit}", "{time}"} {
			if strings.Count(tx[k], p) != 1 {
				t.Errorf("%s %s: %s", lang, k, p)
			}
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
