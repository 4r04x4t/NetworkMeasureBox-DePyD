//go:build !router

package fastcom

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// dirResult is one direction's outcome.
type dirResult struct {
	down        bool
	reason      speed.Reason
	samples     []float64 // Mbit/s, after the warm-up
	samplesTms  []int64   // each sample's end, ms from the window's start
	allSamples  int
	windowBytes uint64
	windowSpan  time.Duration
	stable      *float64 // Mbit/s
	mean        *float64
	peak        *float64
	effective   int
	probe       probe
	countMethod string
	errors      []string
}

// xstream is one transfer stream. Its counter is the payload read (download) or the bytes the
// peer acknowledged (upload, written minus SIOCOUTQ: F-M07-4); tgt is the target it uses now.
type xstream struct {
	r     *run
	down  bool
	ts    []*target
	tgt   atomic.Int32
	moved atomic.Uint64 // bytes of closed connections (upload: acknowledged at the close)
	mu    sync.Mutex
	cur   *hconn // upload: the open connection, read by the sampler
	read  atomic.Uint64
	carry atomic.Bool
	buf   []byte
	rnd   *rand.ChaCha8
	err   error
	noAck atomic.Bool
}

// transfer runs one direction: streamCount streams spread over the targets (stream i on
// target i mod n), the window, the sampler and the loaded-latency probe. Every stream and
// socket has ended before it returns (F-M07-6).
func (r *run) transfer(ts []*target, down bool) *dirResult {
	res := &dirResult{down: down, countMethod: "read"}
	if !down {
		res.countMethod = "acked"
	}
	wctx, cancel := r.req.Clock.WithTimeout(r.ctx, r.e.tm.window)
	defer cancel()
	streams, err := r.makeStreams(ts, down)
	if err != nil {
		res.reason = speed.ReasonProtocolError
		return res
	}
	var wg sync.WaitGroup
	for _, st := range streams {
		wg.Add(1)
		go func() { defer wg.Done(); st.run(wctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); r.probe(wctx, ts[0], r.e.tm.warmup, &res.probe) }()
	r.sampleLoop(wctx, res, streams, ts)
	cancel()
	wg.Wait()
	r.judge(res, streams)
	return res
}

func (r *run) makeStreams(ts []*target, down bool) ([]*xstream, error) {
	out := make([]*xstream, streamCount)
	for i := range out {
		st := &xstream{r: r, down: down, ts: ts, buf: make([]byte, bufSize)}
		st.tgt.Store(int32(i % len(ts))) // #nosec G115 -- < 16
		if !down {
			var seed [32]byte
			if err := r.e.deps.Random(seed[:]); err != nil {
				return nil, err
			}
			st.rnd = rand.NewChaCha8(seed)
		}
		out[i] = st
	}
	return out, nil
}

// sampleLoop takes a sample every tm.sample until the window ends: the bytes of all streams
// since the last sample, on Mono (F-M07-9: the warm-up is cut by time).
func (r *run) sampleLoop(ctx context.Context, res *dirResult, streams []*xstream, ts []*target) {
	clk := r.req.Clock
	start := clk.Mono()
	last := make([]uint64, len(streams))
	prevT, prevTotal := start, uint64(0)
	for {
		err := clk.Sleep(ctx, r.e.tm.sample)
		now := clk.Mono()
		total := r.collect(streams, last, ts, prevT.Sub(start) >= r.e.tm.warmup)
		r.sample(res, start, prevT, now, total-prevTotal)
		prevT, prevTotal = now, total
		if err != nil {
			return
		}
	}
}

// sample keeps one sample when its whole interval lies after the warm-up and inside the window.
func (r *run) sample(res *dirResult, start, from, to clock.Mono, delta uint64) {
	span := to.Sub(from)
	res.allSamples++
	if span <= 0 || from.Sub(start) < r.e.tm.warmup || to.Sub(start) > r.e.tm.window+r.e.tm.sample/2 {
		return
	}
	res.windowBytes += delta
	res.windowSpan += span
	if len(res.samples) < 64 {
		res.samples = append(res.samples, float64(delta)*8/span.Seconds()/1e6)
		res.samplesTms = append(res.samplesTms, to.Sub(start).Milliseconds())
	}
}

// collect reads every stream's counter; inWindow adds the new bytes to each stream's target.
func (r *run) collect(streams []*xstream, last []uint64, ts []*target, inWindow bool) uint64 {
	var total uint64
	for i, st := range streams {
		n := st.count()
		d := n - last[i]
		last[i] = n
		total += n
		if inWindow && d > 0 {
			t := ts[st.tgt.Load()]
			t.mu.Lock()
			if st.down {
				t.bytesDown += d
			} else {
				t.bytesUp += d
			}
			t.mu.Unlock()
		}
	}
	return total
}

// count is the stream's counted bytes now.
func (st *xstream) count() uint64 {
	if st.down {
		return st.read.Load()
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	n := st.moved.Load()
	if st.cur != nil {
		n += st.acked(st.cur)
	}
	return n
}

// acked is what the peer acknowledged of c's writes (st.mu held). After the connection is
// closed SIOCOUTQ can no longer be read: the last value read stands. When it could never be read
// the written bytes count and the direction says so (never silently).
func (st *xstream) acked(c *hconn) uint64 {
	w := c.raw.written.Load()
	q, ok := outq(c.raw.Conn)
	switch {
	case ok:
		c.ackOK, c.lastAck = true, w-min(q, w)
	case !c.ackOK:
		st.noAck.Store(true)
		return w
	}
	return c.lastAck
}

// run repeats sessions until ctx ends; after moveAfter failures in a row the stream moves to
// the next target (F-M07-7); a refusal stops the run.
func (st *xstream) run(ctx context.Context) {
	fails := 0
	for ctx.Err() == nil {
		err := st.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			fails = 0
			continue
		}
		if ref := refusalOf(err); ref != nil {
			st.r.refuse(ref)
			return
		}
		if st.err == nil {
			st.err = err
		}
		st.ts[st.tgt.Load()].addError(string(reasonOf(err)))
		if fails++; fails >= moveAfter {
			st.tgt.Store((st.tgt.Load() + 1) % int32(len(st.ts))) // #nosec G115 -- <= 5
			fails = 0
		}
		if st.r.req.Clock.Sleep(ctx, st.r.e.tm.retry) != nil {
			return
		}
	}
}

// session is one connection: requests until the server closes it (nil) or a failure.
func (st *xstream) session(ctx context.Context) error {
	t := st.ts[st.tgt.Load()]
	c, err := st.r.dial(ctx, t.ep, !st.down)
	if err != nil {
		return err
	}
	if !st.down {
		st.mu.Lock()
		st.cur = c
		st.mu.Unlock()
	}
	defer st.release(c)
	for ctx.Err() == nil {
		var again bool
		if st.down {
			again, err = st.download(ctx, c, t)
		} else {
			again, err = st.upload(ctx, c, t)
		}
		if err != nil || !again {
			return err
		}
	}
	return nil
}

// release closes c; for an upload the acknowledged bytes are kept (read before the close).
func (st *xstream) release(c *hconn) {
	if st.down {
		c.close()
		return
	}
	st.mu.Lock()
	st.moved.Add(st.acked(c))
	st.cur = nil
	st.mu.Unlock()
	closeConn(c.raw.Conn, true)
	c.stop()
}

// download GETs range/0-26214400 and counts its body into the static buffer.
func (st *xstream) download(ctx context.Context, c *hconn, t *target) (bool, error) {
	if err := st.r.send(c, "GET", t.request(downRange), 0); err != nil {
		return false, err
	}
	h, err := st.r.head(ctx, c, st.r.e.tm.head)
	if err != nil {
		return false, err
	}
	body := plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits())
	var got int64
	for {
		n, err := body.Read(st.buf)
		got += int64(n)
		if n > 0 {
			st.carry.Store(true)
			st.read.Add(uint64(n)) // #nosec G115 -- n > 0
			st.r.account(n, true)
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if got > downMaxPerReq {
			return false, fail(speed.ReasonProtocolError, errors.New("body longer than asked"))
		}
		if errors.Is(err, io.EOF) {
			return keepAlive(h), nil
		}
		if err != nil {
			return false, err
		}
	}
}

// upload POSTs upLength random bytes (fresh per write, F-M07-3) to range/0-10000000.
func (st *xstream) upload(ctx context.Context, c *hconn, t *target) (bool, error) {
	if err := st.r.send(c, "POST", t.request("/range/0-"+strconv.Itoa(upLength)), upLength); err != nil {
		return false, err
	}
	for left := upLength; left > 0; {
		b := st.buf[:min(left, len(st.buf))]
		_, _ = st.rnd.Read(b)
		n, err := c.conn.Write(b)
		st.r.account(n, false)
		if n > 0 {
			st.carry.Store(true)
		}
		left -= n
		if err != nil {
			return false, err
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
	h, err := st.r.head(ctx, c, st.r.e.tm.head)
	if err != nil {
		return false, err
	}
	if _, err := readAll(c, h, 4<<10); err != nil {
		return false, err
	}
	return keepAlive(h), nil
}

// judge sets the direction's figures and reason (brief 3.3, 3.5).
func (r *run) judge(res *dirResult, streams []*xstream) {
	for _, st := range streams {
		if st.carry.Load() {
			res.effective++
		}
		if st.noAck.Load() {
			res.countMethod = "written"
		}
		if st.err != nil && len(res.errors) < maxDirErrors {
			res.errors = append(res.errors, string(reasonOf(st.err)))
		}
	}
	switch {
	case r.stopped():
		res.reason = r.stopReason()
		return
	case len(res.samples) == 0:
		res.reason = ReasonNoSamples
		if res.allSamples == 0 || res.windowBytes == 0 {
			res.reason = speed.ReasonNoData
		}
		return
	}
	if res.windowBytes == 0 {
		res.reason = speed.ReasonNoData
		return
	}
	s, _ := stableMbps(res.samples)
	m := float64(res.windowBytes) * 8 / res.windowSpan.Seconds() / 1e6
	p := slicesMax(res.samples)
	res.stable, res.mean, res.peak = &s, &m, &p
	if lk := r.req.Link.SpeedBps; lk > 0 && s*1e6 > float64(lk)*1.05 {
		res.stable, res.reason = nil, speed.ReasonImpossibleResult
	}
}

func slicesMax(v []float64) float64 {
	m := v[0]
	for _, x := range v[1:] {
		m = max(m, x)
	}
	return m
}
