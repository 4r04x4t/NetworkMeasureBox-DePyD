package client

import "time"

// Receive window of a download (FIX-rcvbuf, spec/vectors/speed/iperf3-recv-window.json): the kernel
// receive buffer of each receiving stream and the receiver's RTT, read at the window's end. A
// TCP receiver never takes more than its usable window per RTT, so these bound the rate the
// box is able to measure.

// SockRecvBuffer limits (bytes asked with SO_RCVBUF; the kernel doubles the figure for its own
// overhead and clamps the request to net.core.rmem_max).
const (
	minSockRecvBuffer = 4 << 10
	maxSockRecvBuffer = 4 << 20
)

// RecvWindow is what the receiving streams' sockets held at the window's end.
type RecvWindow struct {
	Known    bool          // every receiving stream was read
	Fixed    bool          // the buffer was asked with SO_RCVBUF (no kernel autotuning)
	BufBytes []int         // SO_RCVBUF read back per stream (kernel bytes, overhead included)
	RTT      time.Duration // the largest receiver RTT of the streams; 0 when the kernel had none
}

// SockBufFunc sets SO_RCVBUF to set bytes when set > 0, then reads it back (kernel bytes).
type SockBufFunc func(conn any, set int) (int, bool)

// sizeRecvBuffer asks the configured receive buffer on a receiving stream before data flows.
// A refused setsockopt is a failure: a silent kernel default would change what is measured.
func (s *session) sizeRecvBuffer(st *stream) bool {
	if st.sender || s.cfg.SockRecvBuffer == 0 {
		return true
	}
	_, ok := s.deps.SockBuf(st.conn, s.cfg.SockRecvBuffer)
	return ok
}

// recvWindow reads the receiving streams at the window's end; any stream not read leaves the
// whole value unknown.
func (s *session) recvWindow() RecvWindow {
	w := RecvWindow{Known: true, Fixed: s.cfg.SockRecvBuffer > 0}
	for _, st := range s.snapshot() {
		if st.sender {
			continue
		}
		b, ok := s.deps.SockBuf(st.conn, 0)
		ti, tok := s.deps.TCPInfo(st.conn)
		if !ok || !tok {
			return RecvWindow{}
		}
		w.BufBytes = append(w.BufBytes, b)
		rtt := ti.RcvRTT
		if rtt <= 0 {
			rtt = ti.RTT
		}
		w.RTT = max(w.RTT, rtt)
	}
	if len(w.BufBytes) == 0 {
		return RecvWindow{}
	}
	return w
}
