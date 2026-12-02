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

// T-C03-40 (REQ-RM-1044, REQ-WP-0067), C-03b's half of the 7D conformance set for one component
// end to end, in one process on the unit tier: structured lines in the file, debug for this
// component only with an end, the flash writes of a clean stop bounded, and after a reboot the
// warnings in the persistent tail while the ring and the raised level are gone. The crash
// evidence half (records, restart reason) is C-03c's; the namespace tier is not run (F-06b).
func TestConformance7D(t *testing.T) {
	f := compFolders(t, "netd")
	clk := fake.New(testStart, nil)
	c, l := tailProc(t, clk, f, CompNetd(), 1)
	if _, err := l.SetLevel(LevelDebug, 10*time.Minute, "owner"); err != nil {
		t.Fatal(err)
	}
	l.Debug("dhcp_detail", "a debug detail", Iface("iface", "eth9"))
	l.Warn("dhcp_offer_timeout", "no offer", Iface("iface", "eth9"), Dur("waited_ms", 3*time.Second))
	clk.Advance(10 * time.Minute)
	(&bed{t: t, ctx: tierCtx(t)}).waitFor("the end of the debug window", func() bool { return l.st.level.effective() == LevelInfo })
	l.Debug("dhcp_detail", "after the window", Int("n", 2))
	if _, err := l.SetLevel(LevelTrace, time.Hour, "owner"); err != nil { // raised again, until after the reboot
		t.Fatal(err)
	}
	c.Close()
	file := readAll(t, f.logPath)
	for _, ln := range strings.Split(strings.TrimSpace(string(file)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(ln), &m); err != nil || m["time"] == nil || m["comp"] != "netd" {
			t.Fatalf("not a structured line: %s", ln)
		}
	}
	if !strings.Contains(string(file), `"msg":"a debug detail"`) || strings.Contains(string(file), `"msg":"after the window"`) {
		t.Errorf("the debug window in the file:\n%s", file)
	}
	if ops := l.st.tail.ops.Load(); ops != 1 {
		t.Errorf("%d writes to PERSIST at the clean stop, want 1", ops)
	}
	clk.NewBoot(30 * time.Second)
	c2, l2 := tailProc(t, clk, f, CompNetd(), 1)
	defer c2.Close()
	if l2.st.level.effective() != LevelInfo {
		t.Error("a raised level survived the reboot")
	}
	tail, _ := os.ReadFile(filepath.Join(f.persistPath, "netd.jsonl")) // #nosec G304 -- the test's own folder
	if !strings.Contains(string(tail), `"event":"dhcp_offer_timeout"`) {
		t.Error("the warning is not in the persistent tail after the reboot")
	}
	for _, r := range allRecords(c2) {
		if strings.Contains(string(r), "dhcp_offer_timeout") {
			t.Error("the new process's ring holds a line of the boot before")
		}
	}
}
