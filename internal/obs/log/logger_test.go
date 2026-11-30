package log

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// T-C03-03 (KF-0173, REQ-CL-0304): Error and Crit carry err and the call-site stack whose first
// frame is the caller; Warn may carry err without a stack.
func TestErrorCarriesStack(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompSpeed(), ComponentOptions{})
	l.Error("schedule_failed", "the scheduler failed", errors.New("cron: bad field"), Int("n", 1))
	l.Crit("db_lost", "the store is gone", errors.New("closed"))
	l.WarnErr("retry", "retrying", errors.New("timeout"))
	for _, ev := range []string{"schedule_failed", "db_lost"} {
		got := b.lines(ev)
		if len(got) != 1 {
			t.Fatalf("%s: %d lines", ev, len(got))
		}
		stack, _ := got[0]["stack"].(string)
		first := strings.SplitN(stack, "\n", 2)[0]
		if got[0]["err"] == nil || !strings.Contains(first, "TestErrorCarriesStack") || !strings.Contains(first, "log/logger_test.go:") {
			t.Errorf("%s: err %v, first frame %q", ev, got[0]["err"], first)
		}
		if strings.Count(stack, "\n") >= stackFrames {
			t.Errorf("%s: more than %d frames", ev, stackFrames)
		}
	}
	if w := b.lines("retry"); len(w) != 1 || w[0]["err"] != "timeout" || w[0]["stack"] != nil {
		t.Errorf("warn with err: %v", w)
	}
}

// T-C03-04 (T-LOG-2; REQ-CL-0429, PF-02, C03-R07): the default level is info; an invalid level
// gives info and one warn line; a deliberate DEBUG is kept and noted in the status (Q1,
// provisional); log_started names the level, the sinks and why one is off.
func TestDefaultAndConfiguredLevel(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompProbe(), ComponentOptions{})
	if got := l.st.level.effective(); got != LevelInfo {
		t.Errorf("default level %s", got)
	}
	start := b.lines("log_started")
	if len(start) != 1 || start[0]["values"].(map[string]any)["level"] != "info" {
		t.Fatalf("log_started: %v", start)
	}
	file := start[0]["values"].(map[string]any)["file"].(map[string]any)
	if file["on"] != false || file["off"] != OffNoRoot {
		t.Errorf("log_started file: %v", file)
	}
	b.core.Apply(Settings{Level: "VERBOSE", FileEnabled: true, ConsoleEnabled: true})
	if got := l.st.level.effective(); got != LevelInfo {
		t.Errorf("an invalid level gave %s", got)
	}
	inv := b.lines("config.invalid_value")
	if len(inv) != 1 || inv[0]["level"] != "warn" || inv[0]["values"].(map[string]any)["used"] != "INFO" {
		t.Errorf("config.invalid_value: %v", inv)
	}
	b.core.Apply(Settings{Level: "debug", ConsoleEnabled: true})
	if got := l.st.level.effective(); got != LevelDebug {
		t.Errorf("a configured DEBUG gave %s", got)
	}
	d := detailsOf(t, b.core)
	if c := d["components"].([]any)[0].(map[string]any); c["level_note"] != "debug_configured" {
		t.Errorf("status of a configured DEBUG: %v", c)
	}
	b.core.Apply(Settings{Level: "NOTSET", ConsoleEnabled: true})
	if got := l.st.level.effective(); got != LevelTrace || len(b.lines("config.level_alias")) != 1 {
		t.Errorf("NOTSET gave %s, alias lines %d", got, len(b.lines("config.level_alias")))
	}
}

func detailsOf(t *testing.T, c *Core) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, m := range c.Details() {
		raw, err := json.Marshal(m.Value)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		out[m.Name] = v
	}
	return out
}

// T-C03-09 (T-LOG-9; O-F04-321): repeats within the fixed 60 s window are counted, not written,
// in no sink; the window is not extended by repeats; the count is flushed at the window's end
// and at a clean stop; a caller's repeated is refused; Once keeps its mark for the period.
func TestRepeatSuppression(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{})
	for range 5 {
		l.Info("link_flap", "the link flapped", Iface("iface", "eth9"))
		b.clk.Advance(10 * time.Second)
	}
	// 50 s after the written line: four repeats counted, one line written.
	if got := b.lines("link_flap"); len(got) != 1 || got[0]["values"].(map[string]any)["repeated"] != nil {
		t.Fatalf("lines before the window's end: %v", got)
	}
	b.clk.Advance(10 * time.Second) // the window ends 60 s after the written line
	b.waitFor("the flush line", func() bool { return len(b.lines("link_flap")) == 2 })
	flushed := b.lines("link_flap")[1]
	if flushed["values"].(map[string]any)["repeated"] != 4.0 {
		t.Errorf("flush line: %v", flushed)
	}
	checkSeqContiguous(t, b)
	l.Info("link_flap", "the link flapped", Iface("iface", "eth9")) // opens a new window
	l.Info("link_flap", "the link flapped", Iface("iface", "eth9")) // counted
	l.Info("link_flap", "x", Iface("iface", "eth8"))                // another key
	l.Info("dhcp", "x", Int(keyRepeated, 9))
	if v := b.lines("dhcp")[0]["values"].(map[string]any); v[keyRefused] != keyRepeated || v[keyRepeated] != nil {
		t.Errorf("a caller's repeated: %v", v)
	}
	b.core.Close()
	if got := b.lines("link_flap"); len(got) != 5 || got[4]["values"].(map[string]any)["repeated"] != 1.0 {
		t.Errorf("the pending count at a clean stop: %d lines, last %v", len(got), got[len(got)-1])
	}
	if strings.Count(b.out.String(), `"event":"link_flap"`) != 5 {
		t.Errorf("the stream has suppressed lines:\n%s", b.out.String())
	}
}

func checkSeqContiguous(t *testing.T, b *bed) {
	t.Helper()
	for i, m := range b.lines("") {
		if m["seq"] != float64(i+1) {
			t.Fatalf("seq of line %d is %v", i+1, m["seq"])
		}
	}
}

// T-C03-09: Once(key, 6 h) is true once per period on the monotonic clock, unaffected by a
// wall step (KF-0151: the mark is kept until the period ends).
func TestOncePerPeriod(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompSpeed(), ComponentOptions{})
	if !l.Once("iperf_rested", 6*time.Hour) || l.Once("iperf_rested", 6*time.Hour) {
		t.Fatal("first call false or second true")
	}
	b.clk.StepWall(7 * time.Hour)
	b.clk.Advance(5 * time.Hour)
	if l.Once("iperf_rested", 6*time.Hour) {
		t.Fatal("true before the period ended (a wall step must not end it)")
	}
	b.clk.Advance(time.Hour)
	if !l.Once("iperf_rested", 6*time.Hour) {
		t.Fatal("false after the period")
	}
}
