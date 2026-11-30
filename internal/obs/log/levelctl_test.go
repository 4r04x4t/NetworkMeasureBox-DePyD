package log

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

// restart is a new process of the same component on the same clock and folders.
func restart(t *testing.T, clk *fake.FakeClock, f folders) (*Core, *Logger) {
	t.Helper()
	c, err := NewCore(Options{Clock: clk, PID: 4243, Scrubber: &fakeScrubber{}, Settings: DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	l, err := c.Register(CompNetd(), f.options(1, ramFS(48<<20)))
	if err != nil {
		t.Fatal(err)
	}
	return c, l
}

// T-C03-05 (T-LOG-3; REQ-PP-0152, REQ-PP-0165, C03-R08): debug for 10 minutes on netd changes
// only netd and ends by itself on the monotonic clock; the events carry by; a restart inside the
// window keeps its end (level.json, one boot member); a wall step changes nothing; another boot
// ends the window.
func TestRunTimeLevel(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t)
	netd := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	probe := b.logger(CompProbe(), ComponentOptions{})
	s, err := netd.SetLevel(LevelDebug, 10*time.Minute, "maint:0123456789abcdef")
	if err != nil || s.Level != LevelDebug || !s.HasUntil || s.UntilTS != testStart.Add(10*time.Minute).UnixMilli() {
		t.Fatalf("SetLevel: %+v %v", s, err)
	}
	if netd.st.level.effective() != LevelDebug || probe.st.level.effective() != LevelInfo {
		t.Fatal("another component's level changed")
	}
	checkLevelFile(t, f)
	b.clk.StepWall(2 * time.Hour)
	b.clk.Advance(4 * time.Minute)
	_, l2 := restart(t, b.clk, f) // a restart inside the window, the wall clock stepped by 2 h
	if l2.st.level.effective() != LevelDebug {
		t.Fatal("a restart inside the window lost the level")
	}
	b.clk.StepWall(-4 * time.Hour)
	b.clk.Advance(6*time.Minute - time.Millisecond)
	if netd.st.level.effective() != LevelDebug || l2.st.level.effective() != LevelDebug {
		t.Fatal("the window ended early")
	}
	b.clk.Advance(time.Millisecond)
	b.waitFor("the end of the window", func() bool { return windowEnded(b, netd, l2) })
	checkLevelEvents(t, b.events.all())
	if len(b.lines("log_level_changed")) != 1 || len(b.lines("log_level_restored")) != 1 {
		t.Error("the info lines of the change and the return are missing")
	}
	if _, err := os.Stat(filepath.Join(f.runPath, levelFile)); !os.IsNotExist(err) {
		t.Errorf("level.json after the end: %v", err)
	}
}

// windowEnded: both processes back at info, and the event and the line written (the level goes
// back first, then the event is written).
func windowEnded(b *bed, a, c *Logger) bool {
	return a.st.level.effective() == LevelInfo && c.st.level.effective() == LevelInfo &&
		len(b.events.all()) == 2 && len(b.lines("log_level_restored")) == 1
}

// checkLevelFile: RUN/<comp>/level.json with one boot member (F-04c 3.1 point 2).
func checkLevelFile(t *testing.T, f folders) {
	t.Helper()
	var rec levelRecord
	raw, _ := os.ReadFile(filepath.Join(f.runPath, levelFile)) // #nosec G304 -- the test's own folder
	if json.Unmarshal(raw, &rec) != nil || rec.Boot != "00000001" || rec.Level != "debug" || strings.Count(string(raw), "boot") != 1 {
		t.Fatalf("level.json: %s", raw)
	}
}

// checkLevelEvents: log_level_changed with by, then log_level_restored.
func checkLevelEvents(t *testing.T, ev []string) {
	t.Helper()
	if len(ev) != 2 || !strings.HasPrefix(ev[0], `log_level_changed {"component":"netd","level":"debug","until_ts":`) {
		t.Fatalf("events: %v", ev)
	}
	if !strings.Contains(ev[0], `"by":"maint:0123456789abcdef"`) || ev[1] != `log_level_restored {"component":"netd","level":"info"}` {
		t.Errorf("events: %v", ev)
	}
}

// T-C03-05: a level.json of another boot ends the window at the next start.
func TestLevelOfAnotherBoot(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t)
	netd := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	if _, err := netd.SetLevel(LevelTrace, time.Hour, "owner"); err != nil {
		t.Fatal(err)
	}
	b.core.Close()
	b.clk.NewBoot(time.Minute)
	_, l := restart(t, b.clk, f)
	if l.st.level.effective() != LevelInfo {
		t.Fatal("a level of the boot before was taken")
	}
	if _, err := os.Stat(filepath.Join(f.runPath, levelFile)); !os.IsNotExist(err) {
		t.Errorf("level.json of another boot was kept: %v", err)
	}
}

// T-C03-88 (O-F04-364, O-F04-536 C-03's part): ttl 0 only with info and above; 1..59 s and more
// than 24 h refused with range; the vectors of log/level-ttl.
func TestTTLRules(t *testing.T) {
	for _, v := range loadVectors(t, "level-ttl.json", "level_ttl") {
		var in struct {
			Level string `json:"level"`
			TTLS  int64  `json:"ttl_s"`
		}
		var want struct {
			Accepted bool   `json:"accepted"`
			Code     string `json:"code"`
		}
		if json.Unmarshal(v.Input, &in) != nil || json.Unmarshal(v.Expect, &want) != nil {
			t.Fatalf("%s: bad vector", v.ID)
		}
		l, _ := ParseLevel(in.Level)
		if err := CheckTTL(l, in.TTLS); (err == nil) != want.Accepted {
			t.Errorf("%s: %s ttl %d: %v, want accepted %v", v.ID, in.Level, in.TTLS, err, want.Accepted)
		}
	}
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{})
	if s, err := l.SetLevel(LevelWarn, 0, "cli"); err != nil || s.HasUntil {
		t.Fatalf("warn until restart: %+v %v", s, err)
	}
	if _, err := l.SetLevel(LevelDebug, 0, "cli"); err != ErrRange {
		t.Fatalf("debug until restart: %v", err)
	}
}
