package iperf3

import (
	"context"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/fakeserver"
)

// FIX-rcvbuf: the rule and its vectors are spec/vectors/speed/iperf3-recv-window.json.

func TestSockRecvBufferFromBudget(t *testing.T) {
	for _, c := range []struct{ budget, streams, want int }{
		{0, 2, 0},               // no budget: autotuned
		{1 << 20, 1, 512 << 10}, // the kernel doubles it: 1 MiB held
		{1 << 20, 2, 256 << 10}, // 2 x 2 x 256 KiB = 1 MiB
		{1 << 20, 4, 128 << 10}, // 4 x 2 x 128 KiB = 1 MiB
		{16 << 10, 4, 4 << 10},  // floor of the client
		{64 << 20, 1, 4 << 20},  // ceiling of the client
		{1 << 20, 0, 0},         // no streams
	} {
		if got := sockRecvBuffer(c.budget, c.streams); got != c.want {
			t.Errorf("sockRecvBuffer(%d, %d) = %d, want %d", c.budget, c.streams, got, c.want)
		}
	}
	if b := RouterLimits().RecvMemBudget; b <= 0 || b > 1<<20 {
		t.Errorf("router budget %d: must be set and at most 1 MiB", b)
	}
	if b := DefaultLimits().RecvMemBudget; b != 0 {
		t.Errorf("PC budget %d: the PC autotunes", b)
	}
}

func TestWindowLimitedFlag(t *testing.T) {
	// Device test 10 with the old buffer: 2 x 128 KiB kernel buffers, 150 ms: bound 14 Mbit/s.
	w := client.RecvWindow{Known: true, Fixed: true, BufBytes: []int{128 << 10, 128 << 10}, RTT: 150 * time.Millisecond}
	bound := windowBound(w)
	if want := 2.0 * (128 << 10) * 8 / 0.15; bound != want {
		t.Fatalf("bound %v, want %v", bound, want)
	}
	for _, c := range []struct {
		name string
		w    client.RecvWindow
		rate float64
		want *bool
	}{
		{"router-at-the-cap", w, 7.84e6, ptr(true)},
		{"line-limited", w, 2e6, ptr(false)},
		{"autotuned-absent", client.RecvWindow{Known: true, BufBytes: w.BufBytes, RTT: w.RTT}, 7.84e6, nil},
		{"not-read-absent", client.RecvWindow{Fixed: true}, 7.84e6, nil},
		{"no-rtt-absent", client.RecvWindow{Known: true, Fixed: true, BufBytes: w.BufBytes}, 7.84e6, nil},
		{"no-rate-absent", w, 0, nil},
	} {
		got := windowLimited(c.w, c.rate)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: limited %v, want %v", c.name, deref(got), deref(c.want))
		}
	}
}

// fakeSockBuf is a kernel that doubles each SO_RCVBUF asked and remembers it per connection.
type fakeSockBuf struct {
	mu     sync.Mutex
	asked  []int
	held   map[any]int
	refuse bool
}

func (f *fakeSockBuf) call(conn any, set int) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held == nil {
		f.held = map[any]int{}
	}
	if set > 0 {
		if f.refuse {
			return 0, false
		}
		f.asked = append(f.asked, set)
		f.held[conn] = 2 * set
	}
	if v, ok := f.held[conn]; ok {
		return v, true
	}
	return 131072, true // autotuned
}

func windowDownload(t *testing.T, limits Limits, sb *fakeSockBuf, streams int) (speed.Result, record) {
	t.Helper()
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	clk := newClock()
	e, err := New(Deps{Random: seeded(), Version: testIdentity, CPUTime: (&cpuStub{}).read, CPUs: 1,
		TCPInfo: fakeTCPInfo, SockBuf: sb.call}, limits)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := request(clk, srv, speed.DirectionDown, streams)
	res := runDrivenNeed(t, context.Background(), e, clk, req, uint64(streams)*64<<10, srv) // #nosec G115 -- a small test size
	return res, decodeRecord(t, res)
}

// The router asks its budget's buffer on every download stream and records the window.
func TestRouterAsksTheBudgetBuffer(t *testing.T) {
	sb := &fakeSockBuf{}
	res, rec := windowDownload(t, RouterLimits(), sb, 2)
	if res.Reason != "" || len(rec.Tries) != 1 {
		t.Fatalf("reason %q %s", res.Reason, res.RawJSON)
	}
	if len(sb.asked) != 2 || sb.asked[0] != 256<<10 || sb.asked[1] != 256<<10 {
		t.Errorf("asked %v, want 2 x 256 KiB", sb.asked)
	}
	tr := rec.Tries[0]
	if tr.RecvBufAsked == nil || *tr.RecvBufAsked != 256<<10 || len(tr.RecvBufKernel) != 2 || tr.RecvBufKernel[0] != 512<<10 {
		t.Errorf("record asked %v kernel %v", deref(tr.RecvBufAsked), tr.RecvBufKernel)
	}
	if tr.RecvRTTMs == nil || *tr.RecvRTTMs != 5 || tr.WindowBound == nil || tr.WindowLimited == nil {
		t.Fatalf("record rtt %v bound %v limited %v", deref(tr.RecvRTTMs), deref(tr.WindowBound), deref(tr.WindowLimited))
	}
	if want := *tr.RateBps >= windowLimitedAt**tr.WindowBound; *tr.WindowLimited != want {
		t.Errorf("limited %v at rate %v of bound %v", *tr.WindowLimited, *tr.RateBps, *tr.WindowBound)
	}
}

// The PC autotunes: nothing asked, the kernel's buffers recorded, the flag absent.
func TestPCAutotunesAndLeavesTheFlagAbsent(t *testing.T) {
	sb := &fakeSockBuf{}
	res, rec := windowDownload(t, DefaultLimits(), sb, 2)
	if res.Reason != "" {
		t.Fatalf("reason %q", res.Reason)
	}
	tr := rec.Tries[0]
	if len(sb.asked) != 0 || tr.RecvBufAsked != nil || tr.WindowLimited != nil || len(tr.RecvBufKernel) != 2 {
		t.Errorf("asked %v record asked %v limited %v kernel %v", sb.asked, deref(tr.RecvBufAsked), deref(tr.WindowLimited), tr.RecvBufKernel)
	}
}

// A refused SO_RCVBUF fails the stream: a silent kernel default would change the measurement.
func TestRefusedRecvBufferFailsTheStream(t *testing.T) {
	sb := &fakeSockBuf{refuse: true}
	res, _ := windowDownload(t, RouterLimits(), sb, 1)
	if res.Reason != speed.ReasonStreamFailed || res.DownBps != nil {
		t.Errorf("reason %q down %v", res.Reason, deref(res.DownBps))
	}
}
