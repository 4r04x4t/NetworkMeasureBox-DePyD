package log

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func seqs(p Page) []int64 {
	out := make([]int64, 0, len(p.Records))
	for _, r := range p.Records {
		var m struct {
			Seq int64 `json:"seq"`
		}
		_ = json.Unmarshal(r, &m)
		out = append(out, m.Seq)
	}
	return out
}

func ringSize(c *Core) (lines, high, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ring.low.n + c.ring.high.n, c.ring.high.n, c.ring.low.bytes + c.ring.high.bytes
}

// T-C03-14 (T-LOG-4; O-F04-038): 5,000 lines or 2 MiB; under a debug flood the reserved share
// keeps 1,000 lines of info and above; debug is kept at info and trace only while trace is on.
func TestRingLimitsAndReservedShare(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompProbe(), ComponentOptions{})
	for i := range 1200 {
		l.Info("tick", "a tick", Int("i", int64(i)))
	}
	for i := range 10000 {
		l.Debug("detail", "a detail", Int("i", int64(i)))
	}
	lines, high, _ := ringSize(b.core)
	if lines != RingLines || high != ringHighLines {
		t.Fatalf("after a debug flood: %d lines, %d of info and above", lines, high)
	}
	l.Trace("packet", "a packet")
	if len(b.lines("packet")) != 0 {
		t.Fatal("a trace line was kept while the component is at info")
	}
	if _, err := l.SetLevel(LevelTrace, 10*time.Minute, "owner"); err != nil {
		t.Fatal(err)
	}
	l.Trace("packet", "a packet")
	if len(b.lines("packet")) != 1 {
		t.Fatal("a trace line was not kept while the component is at trace")
	}
	big := strings.Repeat("x", 2000)
	for i := range 2000 {
		l.Warn("big", "a big line", Str("text", big), Int("i", int64(i)))
	}
	if lines, _, bytes := ringSize(b.core); bytes > RingBytes || lines >= RingLines {
		t.Fatalf("ring holds %d lines of %d bytes", lines, bytes)
	}
	if strings.Contains(b.out.String(), `"event":"detail"`) {
		t.Fatal("a debug line reached the stream at info")
	}
}

// T-C03-14 (O-F04-320, O-F04-353): filters, q only over event, msg, err and values, the merge of
// both queues by seq, the cursor, lost counted by seq gaps of either queue (filtered lines are not
// lost), and paging with more both ways.
func TestRingReading(t *testing.T) {
	b := newBed(t)
	l := b.logger(CompNetd(), ComponentOptions{})
	b.core.Apply(Settings{Level: "DEBUG", ConsoleEnabled: true})
	base := b.core.Tail(Filter{}).Cursor.Seq
	l.Sub("dhcp").Info("offer", "an Offer came", Iface("iface", "eth9"))
	l.Debug("detail", "debug one", Int("n", 1))
	l.Sub("pppoe").Warn("padi_timeout", "no answer", Code("state", "Discovery"))
	l.Debug("detail", "debug two", Int("n", 2))
	all := b.core.Tail(Filter{After: &Cursor{Boot: b.core.cursorBoot(), PID: 4242, Seq: base}})
	if got := seqs(all); len(got) != 4 || got[0] != base+1 || got[3] != base+4 {
		t.Fatalf("merged by seq: %v", got)
	}
	checks := []struct {
		f    Filter
		want int
	}{
		{Filter{MinLevel: LevelInfo, LevelSet: true, Comp: "netd"}, 2}, {Filter{Sub: "dhcp"}, 1}, {Filter{Comp: "ne", Sub: "pp"}, 1},
		{Filter{Q: "OFFER"}, 1}, {Filter{Q: "eth9"}, 1}, {Filter{Q: "discovery"}, 1}, {Filter{Q: "boot"}, 0},
		{Filter{Q: "level"}, 0}, {Filter{Comp: "web"}, 0},
	}
	for _, c := range checks {
		c.f.After = &Cursor{Boot: b.core.cursorBoot(), PID: 4242, Seq: base}
		if got := b.core.Tail(c.f); len(got.Records) != c.want {
			t.Errorf("filter %+v: %d records, want %d", c.f, len(got.Records), c.want)
		}
	}
	page := b.core.Tail(Filter{Limit: 2, After: &Cursor{Boot: b.core.cursorBoot(), PID: 4242, Seq: base}})
	if got := seqs(page); !page.More || len(got) != 2 || got[0] != base+1 || page.Cursor.Seq != base+2 {
		t.Errorf("forward page: %v more %v cursor %d", got, page.More, page.Cursor.Seq)
	}
	newest := b.core.Tail(Filter{Limit: 2})
	if got := seqs(newest); !newest.More || len(got) != 2 || got[1] != base+4 || got[0] != base+3 {
		t.Errorf("newest page: %v more %v", got, newest.More)
	}
}

// T-C03-14 (O-F04-320): lost after the cursor counts the lines that fell out of the ring from
// either queue; lines the ring holds but the filter leaves out are not lost. No stream: under load
// its queue fills during the flood and its sink_failed line (rightly) adds a line the counts here
// do not hold.
func TestRingLost(t *testing.T) {
	b := newBed(t, func(o *Options) { o.Stdout = nil })
	l := b.logger(CompNetd(), ComponentOptions{})
	cur := b.core.Tail(Filter{}).Cursor
	for i := range 900 {
		l.Info("keep", "an info line", Int("i", int64(i)))
	}
	for i := range 5000 {
		l.Debug("flood", "a debug line", Int("i", int64(i)))
	}
	// The ring holds log_started (at the cursor), the 900 info lines and the newest debug lines:
	// every other debug line fell out, and only those count, whatever the filter.
	p := b.core.Tail(Filter{MinLevel: LevelInfo, LevelSet: true, After: &cur})
	lines, _, _ := ringSize(b.core)
	if want := int64(5900 - (lines - 1)); p.Lost != want || len(p.Records) == 0 || !p.More {
		t.Fatalf("lost %d with %d records (more %v), want %d and a full page", p.Lost, len(p.Records), p.More, want)
	}
	for i := range 2000 {
		l.Info("more", "an info line", Int("i", int64(i)))
	}
	p = b.core.Tail(Filter{MinLevel: LevelWarn, LevelSet: true, After: &cur})
	lines, high, _ := ringSize(b.core)
	if want := int64(900 + 5000 + 2000 - lines); p.Lost != want || len(p.Records) != 0 || high > 2900 {
		t.Fatalf("lost %d, want %d (ring %d lines, %d high)", p.Lost, want, lines, high)
	}
	if p.Cursor.Seq != b.core.ring.newest {
		t.Errorf("a page of filtered lines left the cursor at %d, newest %d", p.Cursor.Seq, b.core.ring.newest)
	}
}
