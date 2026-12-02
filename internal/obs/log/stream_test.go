package log

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// T-C03-08 (T-LOG-8; REQ-RE-0286, REQ-TS-0238, PF-30): $JOURNAL_STREAM is read strictly; a
// prefix only when it names standard output's device and inode, never on another file or a pipe.
func TestJournalStream(t *testing.T) {
	refused := []string{"", "1", "1:", ":2", "-1:2", "0x1:2", " 1:2", "1:2 ", "1:2:3", "+1:2", "1;2",
		"123456789012345678901:2", "000000000000000000001:2", "1:000000000000000000002", "1:18446744073709551616",
		"18446744073709551616:1"}
	for _, v := range refused {
		if _, _, ok := ParseJournalStream(v); ok {
			t.Errorf("%q was accepted", v)
		}
	}
	if d, i, ok := ParseJournalStream("18446744073709551615:00042"); !ok || d != 1<<64-1 || i != 42 {
		t.Errorf("the largest value: %d %d %v", d, i, ok)
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var st syscall.Stat_t
	if err := syscall.Fstat(int(file.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("%d:%d", uint64(st.Dev), uint64(st.Ino))
	if !JournalMatches(env, file) {
		t.Error("the matching descriptor got no prefix")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	if JournalMatches(env, w) || JournalMatches(fmt.Sprintf("%d:%d", uint64(st.Dev), uint64(st.Ino)+1), file) {
		t.Error("a pipe or another inode got the prefix")
	}
	b := newBed(t, func(o *Options) { o.Journal = true })
	l := b.logger(CompNetd(), ComponentOptions{})
	l.Error("failed", "it failed", nil)
	l.Warn("degraded", "it is degraded")
	l.Info("normal", "all well")
	b.core.Close()
	for _, want := range []string{`<3>{"time"`, `<4>{"time"`, `<6>{"time"`} {
		if !strings.Contains(b.out.String(), want) {
			t.Errorf("no line with %s in:\n%s", want, b.out.String())
		}
	}
}

func FuzzJournalStream(f *testing.F) {
	for _, s := range []string{"1:2", "", "18446744073709551615:1", "0x1:2", "1:2:3", "-1:2"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, i, ok := ParseJournalStream(s)
		if !ok {
			return
		}
		parts := strings.Split(s, ":")
		if len(parts) != 2 {
			t.Fatalf("%q was accepted", s)
		}
		want := []uint64{d, i}
		for k, p := range parts {
			n, err := strconv.ParseUint(p, 10, 64)
			if len(p) < 1 || len(p) > 20 || strings.Trim(p, "0123456789") != "" || err != nil || n != want[k] {
				t.Fatalf("%q read as %d:%d", s, d, i)
			}
		}
	})
}

// T-C03-74 (O-F04-359): a stream nobody reads (a full pipe): the caller never blocks, the lines
// beyond the queue are dropped and counted, and one sink_failed a minute goes to the other sinks.
func TestStalledStream(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	b := newBed(t, func(o *Options) { o.Stdout = w })
	l := b.logger(CompProbe(), ComponentOptions{})
	text := strings.Repeat("s", 300)
	for i := range 3000 { // about 1 MB: more than the pipe and the queue hold
		l.Info("flood", text, Int("i", int64(i)))
	}
	dropped := b.core.count.dropped[sinkStream].Load()
	if dropped == 0 {
		t.Fatal("nothing was dropped although nobody reads the stream")
	}
	b.waitFor("the sink_failed line", func() bool { return len(b.lines(eventSinkFailed)) == 1 })
	b.clk.Advance(time.Minute)
	l.Info("flood", text, Int("i", -1))
	b.waitFor("the next minute's line", func() bool { return len(b.lines(eventSinkFailed)) == 2 })
	if d := detailsOf(t, b.core)["sinks"].(map[string]any)["stream"].(map[string]any); d["dropped"].(float64) < float64(dropped) {
		t.Errorf("stream status: %v", d)
	}
	_ = r.Close() // the stuck write ends with EPIPE, so the stream can stop
	b.core.Close()
	_ = w.Close()
}
