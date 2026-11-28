package iperf3

import (
	"time"

	"nmb/internal/speed/iperf3/client"
)

// Receive-window sizing and the window-limited flag (FIX-rcvbuf,
// spec/vectors/speed/iperf3-recv-window.json).

const (
	// kernelOverhead: the kernel stores twice the SO_RCVBUF asked (socket(7)), and that
	// doubled figure is what the box's memory pays.
	kernelOverhead = 2
	// windowLimitedAt: a rate at or above this share of the window bound is window-limited.
	// The bound counts the whole kernel buffer, of which TCP offers only part as window: half
	// with tcp_adv_win_scale = 1 (kernels before 6.6), 0.57..0.78 measured on 6.18 with its
	// per-skb scaling ratio (FIX-rcvbuf netem matrix). 0.4 sits below every measured
	// window-limited run and well above a line-limited one (0.15 at 7 Mbit/s with 1 MiB).
	windowLimitedAt = 0.4
	// minStreamRequest, maxStreamRequest: the SO_RCVBUF a stream may ask (client limits).
	minStreamRequest = 4 << 10
	maxStreamRequest = 4 << 20
)

// sockRecvBuffer is the SO_RCVBUF each of streams asks so that the kernel's doubled buffers
// of all streams fit budget; 0 (no budget) leaves the kernel to autotune.
func sockRecvBuffer(budget, streams int) int {
	if budget <= 0 || streams < 1 {
		return 0
	}
	return min(max(budget/(kernelOverhead*streams), minStreamRequest), maxStreamRequest)
}

// windowBound is a rate (bit/s) no download can pass: the sum of the streams' kernel receive
// buffers per receiver RTT; 0 when not known.
func windowBound(w client.RecvWindow) float64 {
	if !w.Known || w.RTT <= 0 {
		return 0
	}
	var sum int
	for _, b := range w.BufBytes {
		sum += b
	}
	return float64(sum) * 8 / w.RTT.Seconds()
}

// windowLimited says whether a download rate was held down by the receive buffer the box
// asked. Only a fixed buffer can tell: an autotuned one grows with the rate, so the result is
// then absent (nil), as it is when the window was not read.
func windowLimited(w client.RecvWindow, rate float64) *bool {
	bound := windowBound(w)
	if !w.Fixed || bound <= 0 || rate <= 0 {
		return nil
	}
	v := rate >= windowLimitedAt*bound
	return &v
}

// rttMs is a duration in milliseconds for the record.
func rttMs(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
