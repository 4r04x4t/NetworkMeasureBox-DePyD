//go:build !router

package cloudflare

import (
	"context"
	"crypto/tls"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"nmb/internal/speed"
)

// run is the state of one Run; nothing of it outlives the Run (no package state, brief 4.4).
type run struct {
	e      *Engine
	req    *speed.Request
	cancel context.CancelFunc
	addr   netip.Addr

	liveDown, liveUp atomic.Uint64 // wire bytes of open sockets
	finDown, finUp   atomic.Uint64 // counted bytes of closed sockets
	inflight         atomic.Uint64 // sum of tcpi_rcv_wnd at close (upper bound, M06-R7)
	tcpInfoMissing   atomic.Bool
	budget           atomic.Bool
	refused          atomic.Pointer[speed.Refused]

	genMu sync.Mutex
	gen   *rand.ChaCha8 // the run's one upload stream, never reseeded (REQ-NH-0009)

	mu  sync.Mutex // guards rec
	rec record
}

func newRun(e *Engine, req *speed.Request, cancel context.CancelFunc) *run {
	r := &run{e: e, req: req, cancel: cancel}
	r.rec.Engine = Code
	r.rec.Method = methodRecord()
	r.rec.Method.Sizes = e.sizes
	return r
}

// seed seeds the run's ChaCha8 stream once with 32 bytes from Deps.Random.
func (r *run) seed() error {
	var s [32]byte
	if err := r.e.d.Random(s[:]); err != nil {
		return err
	}
	r.gen = rand.NewChaCha8(s)
	return nil
}

// fill writes the next bytes of the run's stream into p (no allocation).
func (r *run) fill(p []byte) {
	r.genMu.Lock()
	_, _ = r.gen.Read(p)
	r.genMu.Unlock()
}

// live adds wire bytes of an open socket and stops the run at the byte budget (M06-R7).
func (r *run) live(down, up uint64) {
	r.liveDown.Add(down)
	r.liveUp.Add(up)
	r.check()
}

// usage is the count so far: closed sockets' counts plus open sockets' wire bytes.
func (r *run) usage() speed.Usage {
	return speed.Usage{BytesDown: r.finDown.Load() + r.liveDown.Load(), BytesUp: r.finUp.Load() + r.liveUp.Load()}
}

func (r *run) check() {
	u := r.usage()
	if r.req.Meter != nil {
		r.req.Meter.Store(u)
	}
	b := r.req.Budget
	if !b.Unlimited && u.BytesDown+u.BytesUp+r.inflight.Load() >= b.MaxBytes && !r.budget.Swap(true) {
		r.cancel()
	}
}

// closed moves one socket from the live figure to the closed count: TCP payload received and
// sent from TCP_INFO (unread tails and retransmissions included), else the wrapper's bytes.
func (r *run) closed(conn net.Conn, wireRead, wireWritten uint64) {
	ti, ok := r.e.d.TCPInfo(conn)
	down, up := wireRead, wireWritten
	if ok && ti.HasAcked {
		down = max(ti.BytesReceived, wireRead)
		if ti.HasSent {
			up = max(ti.BytesSent, wireWritten)
		}
		if ti.HasRcvWnd {
			r.inflight.Add(uint64(ti.RcvWnd))
		}
	} else {
		r.tcpInfoMissing.Store(true)
	}
	// Live first, then closed: the figure may lag for a moment, it never counts a socket twice.
	r.liveDown.Add(^(wireRead - 1))
	r.liveUp.Add(^(wireWritten - 1))
	r.finDown.Add(down)
	r.finUp.Add(up)
	r.check()
}

// noteTLS keeps the negotiated version and suite (M06-R9); the first connection's is kept,
// a different later one is marked.
func (r *run) noteTLS(cs tls.ConnectionState) {
	v, c := tls.VersionName(cs.Version), tls.CipherSuiteName(cs.CipherSuite)
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.rec.TLS.Version == "":
		r.rec.TLS.Version, r.rec.TLS.Cipher = v, c
	case r.rec.TLS.Version != v || r.rec.TLS.Cipher != c:
		r.rec.TLS.Mixed = true
	}
}

// refuse records the service's refusal once and stops the whole run (M06-R4).
func (r *run) refuse(ref *speed.Refused) {
	if r.refused.CompareAndSwap(nil, ref) {
		r.e.log("cloudflare_refused", ref.Phase)
		r.cancel()
	}
}
