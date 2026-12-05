package client

import (
	"net"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
)

// FIX-rcvbuf round 2: the window bound's RTT is the queue-free one. A fixed window keeps the
// bottleneck queue full, so the receiver RTT (752 ms in the verifier's bed) is not the path's
// (150 ms); the smallest of the streams' tcpi_min_rtt, their RTT samples and the control
// connection's RTT before data flowed is taken.
func TestRecvWindowTakesTheQueueFreeRTT(t *testing.T) {
	clk := clock.New(time.Date(2026, time.November, 28, 8, 0, 0, 0, time.UTC), nil)
	for _, c := range []struct {
		name string
		ti   TCPInfo
		ctrl time.Duration
		want time.Duration
	}{
		{"min-rtt", TCPInfo{RTT: 700 * time.Millisecond, RcvRTT: 752 * time.Millisecond, MinRTT: 150 * time.Millisecond}, 0, 150 * time.Millisecond},
		{"no-min-rtt-smallest-sample", TCPInfo{RTT: 700 * time.Millisecond, RcvRTT: 752 * time.Millisecond}, 0, 700 * time.Millisecond},
		{"control-before-data", TCPInfo{RTT: 700 * time.Millisecond, RcvRTT: 752 * time.Millisecond}, 151 * time.Millisecond, 151 * time.Millisecond},
	} {
		info := func(any) (TCPInfo, bool) { return c.ti, true }
		buf := func(any, int) (int, bool) { return 1 << 20, true }
		s := newSession(Config{Streams: 1, Reverse: true}, Deps{Clock: clk, TCPInfo: info, SockBuf: buf}, [37]byte{})
		a, b := net.Pipe()
		s.streams = []*stream{{s: s, conn: a}}
		s.ctrlRTT = c.ctrl
		w := s.recvWindow()
		_ = a.Close()
		_ = b.Close()
		if !w.Known || w.MinRTT != c.want || w.RTT != 752*time.Millisecond {
			t.Errorf("%s: min %v rtt %v, want min %v", c.name, w.MinRTT, w.RTT, c.want)
		}
	}
}

// The control connection's RTT is read after its first exchange: tcpi_min_rtt, else its RTT.
func TestReadCtrlRTT(t *testing.T) {
	for _, c := range []struct {
		ti   TCPInfo
		want time.Duration
	}{
		{TCPInfo{RTT: 160 * time.Millisecond, MinRTT: 150 * time.Millisecond}, 150 * time.Millisecond},
		{TCPInfo{RTT: 160 * time.Millisecond}, 160 * time.Millisecond},
	} {
		s := newSession(Config{}, Deps{TCPInfo: func(any) (TCPInfo, bool) { return c.ti, true }}, [37]byte{})
		s.readCtrlRTT()
		if s.ctrlRTT != c.want {
			t.Errorf("%+v: %v, want %v", c.ti, s.ctrlRTT, c.want)
		}
	}
}
