//go:build !router

package routerd

import (
	"net/netip"
	"testing"
	"time"

	"nmb/internal/probe/result"
)

// S-02 P4: the reader handed to the general build's web gives the open outage the id it keeps
// when it closes, refuses arguments out of range with an empty page, and is handed out only
// when a hook is set.
func TestOutageReaderHandOff(t *testing.T) {
	b := newOutageBed(t, lineAnswers, false)
	var got OutageReader
	dm := &daemon{clock: b.clk}
	dm.webDeps.Outages = func(r OutageReader) { got = r }
	ow := dm.newOutage(&ProbeConfig{Targets: []netip.Addr{probeA}, Interval: 500 * time.Millisecond, Outage: OutageConfig{Threshold: time.Second}})
	tx := b.clk.Mono()
	feed := func(o result.Outcome, n int) {
		for range n {
			tx = tx.Add(500 * time.Millisecond)
			ow.feed(result.Result{Outcome: o, TxMono: tx, TxWallMs: testStart().UnixMilli()})
		}
	}
	for range 3 {
		feed(result.LostUnsendable, 3)
		feed(result.Answered, 1)
	}
	feed(result.LostUnsendable, 3)
	dm.outageStarted(ow)
	if got == nil {
		t.Fatal("the reader was not handed out")
	}
	rp := got(0, MaxOutageRows)
	if len(rp.Rows) != 3 || rp.Open == nil || rp.Open.ID != 4 || ow.page(0, MaxOutageRows).Open.ID != 0 {
		t.Fatalf("reader's page: %d rows, open %+v", len(rp.Rows), rp.Open)
	}
	checkOutagePages(t, got)
	feed(result.Answered, 1)
	if last := got(3, 1); len(last.Rows) != 1 || last.Rows[0].ID != 4 {
		t.Fatalf("the closed outage kept another id: %+v", last.Rows)
	}
	dm2 := &daemon{clock: b.clk}
	dm2.outageStarted(ow) // no hook: nothing happens
}

// checkOutagePages: pages of one carry More; arguments out of range give an empty page.
func checkOutagePages(t *testing.T, got OutageReader) {
	t.Helper()
	if p := got(0, 1); len(p.Rows) != 1 || !p.More || p.Open != nil {
		t.Fatalf("page of one of three: %d rows, more %v, open %v", len(p.Rows), p.More, p.Open)
	}
	if p := got(1, 1); len(p.Rows) != 1 || p.Rows[0].ID != 2 || !p.More {
		t.Fatalf("second page of one: %+v", p)
	}
	for _, bad := range [][2]int64{{-1, 1}, {0, 0}, {0, MaxOutageRows + 1}} {
		if p := got(bad[0], int(bad[1])); len(p.Rows) != 0 || p.Open != nil {
			t.Fatalf("%v: %+v", bad, p)
		}
	}
}

// S-02 P4 (S-02a): the status feed is handed out after the probe's start, its line reader
// gives the outage engine's state, and without a probe its Probe member is nil.
func TestStatusFeedHandOff(t *testing.T) {
	b := newOutageBed(t, lineAnswers, false)
	var got *StatusFeed
	dm := &daemon{clock: b.clk}
	dm.webDeps.Status = func(f StatusFeed) { got = &f }
	ow := dm.newOutage(&ProbeConfig{Targets: []netip.Addr{probeA}, Interval: 500 * time.Millisecond, Outage: OutageConfig{Threshold: time.Second}})
	dm.outage = ow
	dm.startMeasureFed(nil) // no probe configured: startMeasure does nothing, the feed still comes
	if got == nil || got.Line == nil || got.Probe != nil {
		t.Fatalf("feed %+v", got)
	}
	if s := got.Line(); s != "unknown" {
		t.Fatalf("line before any sample: %s", s)
	}
	tx := b.clk.Mono()
	for range 4 {
		tx = tx.Add(500 * time.Millisecond)
		ow.feed(result.Result{Outcome: result.LostUnsendable, TxMono: tx, TxWallMs: testStart().UnixMilli()})
	}
	if s := got.Line(); s != "down" {
		t.Fatalf("line after losses: %s", s)
	}
	dm2 := &daemon{clock: b.clk}
	dm2.startMeasureFed(nil) // no hook: nothing happens
}
