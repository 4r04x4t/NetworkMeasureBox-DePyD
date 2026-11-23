package client

import (
	"context"
	"net"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
)

// R3-2 of round 4: a window whose 1-s ticks never came (a 1-s test ends with its first tick; a
// loaded box can be late) still has the loaded latency: the window's last reading adds its RTT.
// The fake clock never moves here, so no tick is delivered at all.
func TestLastSampleCarriesRTT(t *testing.T) {
	clk := clock.New(time.Date(2026, time.November, 23, 8, 0, 0, 0, time.UTC), nil)
	info := func(any) (TCPInfo, bool) {
		return TCPInfo{RTT: 7 * time.Millisecond, SndCwnd: 10, SndMSS: 1000, TotalRetrans: 2}, true
	}
	s := newSession(Config{Streams: 1}, Deps{Clock: clk, TCPInfo: info}, [37]byte{})
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	s.streams = []*stream{{s: s, conn: a, sender: true}}
	got := s.startSampler(context.Background()).finish(s)
	if !got.Known || got.RTTCount != 1 || got.RTTSum != 7*time.Millisecond || got.Retransmits != 2 || got.MaxCwndB != 10000 {
		t.Errorf("samples %+v, want one RTT of 7 ms from the last reading", got)
	}
}
