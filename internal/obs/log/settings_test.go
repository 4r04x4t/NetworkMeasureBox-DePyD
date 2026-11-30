package log

import (
	"context"
	"fmt"
	stdlog "log"
	"strings"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/testbed/reserved"
)

// T-C03-13 (REQ-CL-0248, B11): the defaults of F-04a 3.5.14, and every [logging] key the log
// owns applied live: level, file_enabled, max_bytes and backup_count, console_enabled,
// debug_ttl_min.
func TestSettingsLive(t *testing.T) {
	d := DefaultSettings()
	want := Settings{Level: "INFO", FileEnabled: true, MaxBytes: 5242880, BackupCount: 2, ConsoleEnabled: true,
		DebugTTLMin: 60, RemoteLevel: "INFO"}
	if d != want {
		t.Fatalf("defaults: %+v", d)
	}
	f := compFolders(t, "netd")
	b := newBed(t)
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	s := d
	s.Level, s.MaxBytes, s.BackupCount, s.DebugTTLMin = "WARNING", 1<<20, 1, 5
	b.core.Apply(s)
	if l.st.level.effective() != LevelWarn {
		t.Error("level not applied")
	}
	l.st.file.ask(fileCmd{})
	if bud, _ := l.st.file.state(); bud.FileBytes != 1<<20 || bud.Backups != 1 {
		t.Errorf("rotation not applied: %+v", bud)
	}
	ans, err := l.handleLevel(context.Background(), &ipc.Request{Args: []byte(`{"level":"debug","by":"owner"}`)})
	if err != nil || *ans.(levelAnswer).UntilTS != testStart.Add(5*time.Minute).UnixMilli() {
		t.Errorf("debug_ttl_min not applied: %+v %v", ans, err)
	}
	s.FileEnabled, s.ConsoleEnabled = false, false
	b.core.Apply(s)
	l.st.file.ask(fileCmd{})
	if bud, _ := l.st.file.state(); bud.Enabled || bud.OffReason != OffDisabled {
		t.Errorf("file_enabled false: %+v", bud)
	}
	l.Warn("quiet", "not on the stream")
	b.core.Close()
	if strings.Contains(b.out.String(), `"event":"quiet"`) {
		t.Error("console_enabled false still wrote the stream")
	}
}

// T-C03-42 (REQ-TS-0276): the status details count lines, drops per sink, rotations and the
// persistent writes per component.
func TestStatusCounters(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) { o.Settings.MaxBytes = 64 << 10 })
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	for i := range 500 {
		l.Warn("count", strings.Repeat("c", 200), Int("i", int64(i)))
		if i%100 == 0 {
			l.st.file.ask(fileCmd{})
		}
	}
	l.st.file.ask(fileCmd{})
	b.clk.Advance(TailEvery)
	b.waitFor("the tail flush", func() bool { return l.st.tail.ops.Load() > 0 })
	d := detailsOf(t, b.core)
	if d["lines"].(float64) < 500 || d["rotations"].(float64) < 1 {
		t.Errorf("lines %v rotations %v", d["lines"], d["rotations"])
	}
	sinks := d["sinks"].(map[string]any)
	for _, s := range []string{"stream", "file", "tail", "remote"} {
		if _, ok := sinks[s].(map[string]any)["dropped"]; !ok {
			t.Errorf("no dropped counter for %s: %v", s, sinks[s])
		}
	}
	tail := d["components"].([]any)[0].(map[string]any)["tail"].(map[string]any)
	if tail["persist_ops"].(float64) < 1 || tail["persist_bytes"].(float64) < 1000 {
		t.Errorf("tail counters: %v", tail)
	}
}

// T-C03-01 (C03-R09, KF-0212): standard-library output through the adapter: info, warn only for
// a recovered handler panic, and 50 changing client addresses of one TLS message within 60 s are
// one line with repeated and no address on the stream.
func TestStdlibAdapter(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompWeb(), ComponentOptions{})
	errLog := stdlog.New(l.StdWriter(), "", 0)
	for i := 1; i <= 50; i++ {
		errLog.Printf("http: TLS handshake error from %s: EOF", reserved.IPv4(reserved.BlockInternet, i%254+1).String()+fmt.Sprintf(":%d", 40000+i))
		b.clk.Advance(time.Second)
	}
	errLog.Printf("http: panic serving %s: boom", reserved.IPv6(1, 7).String())
	b.clk.Advance(RepeatWindow)
	b.waitFor("the flush", func() bool { return len(b.lines(eventLibLog)) == 3 })
	b.core.Close()
	out := b.out.String()
	if strings.Count(out, `"event":"lib_log"`) != 3 || !strings.Contains(out, `"repeated":49`) ||
		!strings.Contains(out, `"msg":"http: TLS handshake error from <addr>: EOF"`) {
		t.Errorf("stream:\n%s", out)
	}
	for i := 1; i <= 50; i++ {
		if strings.Contains(out, reserved.IPv4(reserved.BlockInternet, i%254+1).String()) {
			t.Fatalf("an address reached the stream:\n%s", out)
		}
	}
	panics := b.lines(eventLibLog)
	if p := panics[1]; p["level"] != "warn" || !strings.HasPrefix(p["err"].(string), "http: panic serving") ||
		p["msg"] != "http: panic serving <addr>: boom" {
		t.Errorf("the recovered panic: %v", p)
	}
	if raw := b.lines(eventLibRaw); len(raw) != 51 {
		t.Errorf("%d raw debug lines, want 51", len(raw))
	}
}
