//go:build !router

package cloudflare

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/speed/plainhttp"
)

// stream is one of a phase's 4 streams: its connection, its delivered bytes and its drops.
type stream struct {
	r    *run
	down bool
	idx  int
	buf  []byte // the stream's one 64 KiB buffer, reused (REQ-PP-0084)
	dl   atomic.Uint64

	mu      sync.Mutex
	cur     *tconn
	up      upCount
	base    uint64 // upload: acknowledged body bytes of closed connections
	from    clock.Mono
	to      clock.Mono
	gaps    []gap
	drops   []drop
	reconns int
	reqs    int // requests sent (the size sequence; per stream, not reset by a reconnect)
	// lastProg is when a byte last moved on the stream (read, or a write returned), on the
	// run's clock; tail is its value at the window's end. No-progress time counts as
	// uncovered from lastProg on (B1 of the verification of 64c8eea).
	lastProg clock.Mono
	tail     clock.Mono
	written  bool // the acknowledged offset came from bytes written (no TCP_INFO, no SIOCOUTQ)
	outq     bool // it came from bytes written less SIOCOUTQ (no TCP_INFO)
}

// gap is a time without a connection; end zero: still open.
type gap struct{ start, end clock.Mono }

// drop is one dropped connection (M06-R6, M06-R9).
type drop struct {
	Class   string  `json:"class"`
	AtMs    float64 `json:"t_ms"`
	Bytes   uint64  `json:"bytes"`
	RTTus   *uint32 `json:"rtt_us,omitempty"`
	Retrans *uint32 `json:"retrans,omitempty"`
	Lost    *uint32 `json:"lost,omitempty"`
	Reconn  bool    `json:"reconnected"`
}

// nextSize is the stream's next request length: the sequence, then its last size again.
func (st *stream) nextSize() int {
	seq := st.r.e.down
	if !st.down {
		seq = st.r.e.up
	}
	n := seq[min(st.reqs, len(seq)-1)]
	st.reqs++
	return n
}

func newStream(r *run, down bool, idx int) *stream {
	return &stream{r: r, down: down, idx: idx, buf: make([]byte, bufSize)}
}

// mark sets the window; freeze is its end (taken by the coordinator).
func (st *stream) mark(from, to clock.Mono) {
	st.mu.Lock()
	st.from, st.to = from, to
	st.mu.Unlock()
}

func (st *stream) freeze() {
	st.mu.Lock()
	st.to = st.r.req.Clock.Mono()
	st.tail = st.lastProg
	st.mu.Unlock()
}

// progress notes that a byte moved now.
func (st *stream) progress() {
	now := st.r.req.Clock.Mono()
	st.mu.Lock()
	st.lastProg = now
	st.mu.Unlock()
}

// delivered is the stream's count so far: body bytes read (download) or acknowledged body
// bytes (upload, M06-R5).
func (st *stream) delivered() uint64 {
	if st.down {
		return st.dl.Load()
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.deliveredLocked()
}

func (st *stream) deliveredLocked() uint64 {
	if st.down {
		return st.dl.Load()
	}
	return st.base + st.ackedLocked()
}

func (st *stream) ackedLocked() uint64 {
	if st.cur == nil {
		return 0
	}
	wireOff := st.cur.w.written.Load()
	if ti, ok := st.r.e.d.TCPInfo(st.cur.raw); ok && ti.HasAcked {
		wireOff = ti.BytesAcked
	} else if q, ok := st.r.e.d.OutQ(st.cur.raw); ok && q <= wireOff {
		wireOff -= q // written less what the kernel still holds unsent or unacknowledged
		st.outq = true
	} else {
		st.written = true
	}
	return st.up.body(wireOff)
}

// run drives the stream until ctx ends: requests on c, and after a drop a pause and at most
// reconnectsPerStr new connections (the same rule in both directions, NF-6).
func (st *stream) run(ctx context.Context, c *tconn) {
	st.attach(c)
	for {
		err := st.session(ctx, c)
		if ctx.Err() != nil || st.r.refused.Load() != nil {
			st.detach(c)
			return
		}
		clean := errors.Is(err, errClosedClean)
		if clean {
			st.detach(c)
		} else {
			st.dropped(c, err)
			if st.reconns >= reconnectsPerStr || st.r.req.Clock.Sleep(ctx, reconnectPause) != nil {
				return
			}
		}
		nc, oerr := st.r.open(ctx)
		if oerr != nil {
			if clean {
				st.lost() // no new connection after an orderly close: uncovered from now
			}
			return
		}
		if !clean {
			st.reconns++
			st.markReconnected()
		}
		c = nc
		st.attach(c)
	}
}

func (st *stream) attach(c *tconn) {
	st.mu.Lock()
	st.cur = c
	st.up = upCount{}
	st.up.check(c.w.written.Load(), 0)
	st.lastProg = st.r.req.Clock.Mono() // a new connection starts its stall clock
	if n := len(st.gaps); n > 0 && st.gaps[n-1].end.IsZero() {
		st.gaps[n-1].end = st.r.req.Clock.Mono()
	}
	st.mu.Unlock()
}

// detach closes c; the upload's acknowledged offset is read just before the close.
func (st *stream) detach(c *tconn) uint64 {
	st.mu.Lock()
	acked := st.ackedLocked()
	st.base += acked
	st.cur = nil
	st.mu.Unlock()
	c.close()
	return acked
}

// dropped records a drop with its exact class and TCP figures, then closes the connection.
func (st *stream) dropped(c *tconn, err error) {
	d := drop{Class: classify(err), AtMs: ms(st.r.req.Clock.Mono().Sub(st.phaseStart()))}
	if ti, ok := st.r.e.d.TCPInfo(c.raw); ok {
		d.RTTus, d.Retrans, d.Lost = &ti.RTTus, &ti.Retrans, &ti.Lost
	}
	st.detach(c)
	d.Bytes = st.delivered()
	st.mu.Lock()
	st.drops = append(st.drops, d)
	// the connection was lost from its last progress on, not from when the drop was seen
	start := st.r.req.Clock.Mono()
	if !st.lastProg.IsZero() && st.lastProg.Before(start) {
		start = st.lastProg
	}
	st.gaps = append(st.gaps, gap{start: start})
	st.mu.Unlock()
	st.r.e.log("cloudflare_stream_dropped", d.Class)
}

// lost opens a gap from now (no connection, no drop).
func (st *stream) lost() {
	st.mu.Lock()
	st.gaps = append(st.gaps, gap{start: st.r.req.Clock.Mono()})
	st.mu.Unlock()
}

func (st *stream) markReconnected() {
	st.mu.Lock()
	if n := len(st.drops); n > 0 {
		st.drops[n-1].Reconn = true
	}
	st.mu.Unlock()
}

// phaseStart is the window start less the warm-up (t0).
func (st *stream) phaseStart() clock.Mono {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.from.IsZero() {
		return st.r.req.Clock.Mono()
	}
	return st.from.Add(-warmup)
}

// coveredNs is the time of the window the stream had a connection that moved data.
func (st *stream) coveredNs(windowNs uint64) uint64 {
	st.mu.Lock()
	defer st.mu.Unlock()
	return windowNs - min(st.lostLocked(), windowNs)
}

// lostLocked is the time inside the window without a connection.
func (st *stream) lostLocked() uint64 {
	var lost uint64
	open := false
	gaps := st.gaps
	if n := len(gaps); n > 0 && gaps[n-1].end.IsZero() {
		open = true
	}
	if !open && !st.tail.IsZero() {
		// connected at the window's end: the time since its last progress is uncovered too
		gaps = append(gaps[:len(gaps):len(gaps)], gap{start: st.tail})
	}
	for _, g := range gaps {
		s, e := g.start, g.end
		if e.IsZero() || e.After(st.to) {
			e = st.to
		}
		if s.Before(st.from) {
			s = st.from
		}
		if e.After(s) {
			lost += uint64(e.Sub(s)) // #nosec G115 -- positive
		}
	}
	return lost
}

// session runs requests on c until an error.
func (st *stream) session(ctx context.Context, c *tconn) error {
	for {
		var err error
		if st.down {
			err = st.download(ctx, c)
		} else {
			err = st.upload(ctx, c)
		}
		if err != nil {
			return err
		}
	}
}

// download GETs __down with the next size of the sequence and counts its body bytes as they are read.
func (st *stream) download(ctx context.Context, c *tconn) error {
	if err := c.send("GET", pathDown+strconv.Itoa(st.nextSize()), 0); err != nil {
		return err
	}
	h, err := c.head(ctx, "download")
	if err != nil {
		return err
	}
	body := plainhttp.NewBody(c.br, h.ph, plainhttp.DefaultLimits())
	for {
		n, err := body.Read(st.buf)
		if n > 0 {
			st.dl.Add(uint64(n)) // #nosec G115 -- n > 0
			st.progress()
		}
		if errors.Is(err, io.EOF) {
			if h.ph.Close {
				return errClosedClean
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// upload POSTs the next size of the sequence in bytes of the run's random stream; after each write the pair (wire
// offset, body offset) is kept for the acknowledged count (brief 4.2 step 4).
func (st *stream) upload(ctx context.Context, c *tconn) error {
	size := st.nextSize()
	if err := c.send("POST", pathUp, int64(size)); err != nil {
		return err
	}
	st.checkpoint(c, 0)
	for left := size; left > 0; {
		p := st.buf[:min(left, len(st.buf))]
		st.r.fill(p)
		n, err := c.tls.Write(p)
		left -= n
		if n > 0 {
			st.progress()
		}
		st.checkpoint(c, uint64(n)) // #nosec G115 -- n >= 0
		if err != nil {
			return err
		}
	}
	h, err := c.head(ctx, "upload")
	if err != nil {
		return err
	}
	if _, err = c.drain(h, st.buf, bufSize); err != nil {
		return err
	}
	if h.ph.Close {
		return errClosedClean
	}
	return nil
}

// errClosedClean is a complete answer with Connection: close: the server ends the
// connection in order, which is no drop (the stream opens a new one without a pause).
var errClosedClean = errors.New("cloudflare: connection closed after a complete answer")

func (st *stream) checkpoint(c *tconn, n uint64) {
	st.mu.Lock()
	st.up.add(n)
	st.up.check(c.w.written.Load(), st.up.total)
	if len(st.up.cps) > maxCheckpoints {
		if ti, ok := st.r.e.d.TCPInfo(c.raw); ok && ti.HasAcked {
			st.up.trim(ti.BytesAcked)
		}
	}
	st.mu.Unlock()
}

// classify is a drop's exact error class (brief 6 step 1; never a string match on text).
func classify(err error) string {
	var alert tls.AlertError
	var rh tls.RecordHeaderError
	var ne net.Error
	var f *failure
	switch {
	case errors.As(err, &alert):
		if alert == 20 { // bad_record_mac (RFC 8446 6.2)
			return "bad_record_mac"
		}
		return "tls_alert_" + strconv.Itoa(int(alert))
	case errors.As(err, &rh):
		return "record_header"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "unexpected_eof"
	case errors.As(err, &ne) && ne.Timeout():
		return "stall"
	case errors.As(err, &f):
		return string(f.reason)
	}
	return "other"
}
