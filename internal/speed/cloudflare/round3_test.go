//go:build !router

package cloudflare

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/testbed/clock"
)

// B1: a stream that stalls is uncovered from its last progress, not from when the watch
// fired: one stream stalls on its first answer (65,536 bytes, then nothing) and the watch drops
// it about 5 s later; the download is not measured (stream_loss), and the lost time covers the
// window from the stall on.
func TestStallCountsFromLastProgress(t *testing.T) {
	b := newBed(t)
	b.edge.stall = func(conn, req int) bool { return conn == 2+idleSamples && req == 0 }
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	if res.DownBps != nil || res.Reason != ReasonStreamLoss {
		t.Fatalf("stalled stream counted as covered: %q %s", res.Reason, res.RawJSON)
	}
	var maxGap float64
	for _, s := range raw(t, res)["download"].(map[string]any)["stream"].([]any) {
		maxGap = max(maxGap, s.(map[string]any)["gap_ns"].(float64))
	}
	if maxGap < float64(3*time.Second) {
		t.Fatalf("uncovered %v ns: counted from the drop, not from the last progress", maxGap)
	}
}

// B3: the upload is counted from TCP's acknowledged bytes end to end: a kernel that
// acknowledges nothing gives no upload value although bytes were written.
func TestUploadCountsAckedNotWritten(t *testing.T) {
	b := newBed(t)
	b.deps.TCPInfo = func(c any) (TCPInfo, bool) {
		ti, ok := readTCPInfo(c)
		if !ok {
			ti = TCPInfo{}
		}
		ti.BytesAcked, ti.HasAcked = 0, true
		return ti, true
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionUp
	res := b.run(req)
	if res.UpBps != nil || len(paths(b.edge.requests(), "/__up")) == 0 {
		t.Fatalf("upload measured from bytes written: %v", res.UpBps)
	}
}

// Minor: without TCP_INFO the acknowledged offset is bytes written less SIOCOUTQ.
func TestUploadOutQFallback(t *testing.T) {
	b := newBed(t)
	b.deps.TCPInfo = func(any) (TCPInfo, bool) { return TCPInfo{}, false }
	b.deps.OutQ = func(any) (uint64, bool) { return 0, true }
	req := b.request()
	req.Plan.Direction = speed.DirectionUp
	res := b.run(req)
	m := raw(t, res)["method"].(map[string]any)
	if m["upload_count"] != "outq" || res.UpBps == nil {
		t.Fatalf("upload_count %v up %v", m["upload_count"], res.UpBps)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var d net.Dialer
	c, err := d.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if q, ok := readOutQ(c); kernelTCPInfo(t) && (!ok || q != 0) {
		t.Fatalf("SIOCOUTQ on an idle socket: %d %v", q, ok)
	}
}

// B3: the window excludes warm-up bytes: bytes delivered before the window's start never
// count, bytes inside it do.
func TestWindowExcludesWarmup(t *testing.T) {
	clk := clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil)
	r := newRun(&Engine{}, &speed.Request{Clock: clk}, func() {})
	st := newStream(r, true, 0)
	res := &dirResult{down: true, streams: []*stream{st}}
	t0 := clk.Mono()
	st.dl.Store(7_000_000) // planted warm-up bytes
	done := make(chan struct{})
	go func() { r.window(context.Background(), res, t0.Add(warmup), t0.Add(phaseLen)); close(done) }()
	if err := clk.BlockUntilWaiters(1, 0); err != nil {
		t.Fatal(err)
	}
	clk.Advance(warmup)
	if err := clk.BlockUntilPending(1, 0); err != nil { // the coordinator sleeps to the end
		t.Fatal(err)
	}
	st.dl.Add(1234) // inside the window
	clk.Advance(phaseLen - warmup)
	<-done
	if res.bytes != 1234 || res.windowNs != uint64(phaseLen-warmup) {
		t.Fatalf("window bytes %d over %d ns", res.bytes, res.windowNs)
	}
}

// B3: the client address is stored only when it is public.
func TestIsGlobal(t *testing.T) {
	for s, want := range map[string]bool{
		"10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false, "100.64.0.1": false,
		"100.127.255.254": false, "127.0.0.1": false, "169.254.1.1": false, "192.0.2.1": false,
		"fc00::1": false, "fe80::1": false, "2001:db8::1": false, "::1": false,
		"8.8.8.8": true, "100.128.0.1": true, "2a00:1450:4001::1": true,
	} {
		if got := isGlobal(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v want %v", s, got, want)
		}
	}
	var rec record
	rec.setMeta(meta{ClientIP: netip.MustParseAddr("100.64.1.1")})
	if rec.ClientIP != nil {
		t.Fatal("CGNAT address stored")
	}
}

// Minor: a 200 with Connection: close after a complete body is an orderly end, not a drop.
func TestOrderlyCloseIsNoDrop(t *testing.T) {
	b := newBed(t)
	b.edge.closeAfter = true
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	if res.DownBps == nil || raw(t, res)["streams_dropped"] != float64(0) {
		t.Fatalf("orderly close counted as a drop: %q %s", res.Reason, res.RawJSON)
	}
	if strings.Contains(strings.Join(b.logged(), ","), "stream_dropped") {
		t.Fatalf("logged a drop: %v", b.logged())
	}
}
