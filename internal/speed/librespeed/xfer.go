package librespeed

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// Transfer limits (brief M-17 5); bufSize is per build (bufsize_*.go, RTFIX3).
const (
	overAsked   = 64 << 10 // a download body may pass ckSize MiB by this much
	maxStreamF  = 2        // a stream ends after its second failure (one reconnect)
	stallEarly  = 1 << 20  // grace bytes from which a stall is judged
	stallFactor = 8        // the grace's rate over the window's that is a stall
)

// dirResult is one direction's outcome.
type dirResult struct {
	down      bool
	streams   int
	counted   uint64
	length    time.Duration
	early     uint64        // bytes before the counted window (the grace)
	grace     time.Duration // the grace those bytes came in
	reason    speed.Reason
	refused   *speed.Refused
	perStream []uint64
	statuses  []int
	rate      *float64
}

// xstream is one stream of a direction.
type xstream struct {
	r      *run
	ch     choice
	down   bool
	total  *atomic.Uint64
	bytes  atomic.Uint64
	err    error
	buf    []byte
	block  []byte
	status int
	blob   int // the upload body; smaller after a 413 (PERF)
}

// transfer runs one direction: n streams started streamStagger apart, then the window; bytes of
// the first grace and after the window are not counted (worker graceTime).
func (r *run) transfer(ctx context.Context, ch choice, down bool, n int, window time.Duration) *dirResult {
	grace := graceUp
	if down {
		grace = graceDown
	}
	res := &dirResult{down: down, streams: n}
	block, err := r.uploadBlock(down)
	if err != nil {
		res.reason = speed.ReasonProtocolError
		return res
	}
	tctx, cancel := r.budgetCtx(ctx)
	defer cancel()
	var total atomic.Uint64
	streams := make([]*xstream, n)
	var wg sync.WaitGroup
	wg.Add(n)
	go func() { wg.Wait(); cancel() }() // every stream gone: the window ends
	started := 0
	for i := range streams {
		streams[i] = &xstream{r: r, ch: ch, down: down, total: &total, block: block, buf: make([]byte, bufSize), blob: uploadBlob}
		go func(st *xstream) { defer wg.Done(); st.run(tctx) }(streams[i])
		started++
		if i < n-1 && r.req.Clock.Sleep(tctx, streamStagger) != nil {
			break
		}
	}
	wg.Add(started - n) // streams never started
	r.window(tctx, res, &total, grace, window)
	cancel()
	wg.Wait()
	r.judge(ctx, res, streams[:started])
	return res
}

// window sleeps through the grace and the counted part and keeps the counted bytes and time.
func (r *run) window(ctx context.Context, res *dirResult, total *atomic.Uint64, grace, window time.Duration) {
	clk := r.req.Clock
	if clk.Sleep(ctx, grace) != nil {
		return
	}
	a, ta := total.Load(), clk.Mono()
	res.early, res.grace = a, grace
	_ = clk.Sleep(ctx, window-grace)
	b, tb := total.Load(), clk.Mono()
	res.counted, res.length = b-a, min(tb.Sub(ta), window-grace)
}

// stalled: the streams carried at least stallEarly bytes in the grace, then the window's rate
// fell under 1/stallFactor of the grace's. That is the measuring device, not the line: on the
// TL-WR1043ND (RTDONE, row 100) one stream took 6.97 MB in the 1.5 s grace and then 189 KB in
// 8.5 s while nmbd stood at 100 % CPU, and 0.18 Mbit/s was stored for a 40 Mbit/s line.
func (d *dirResult) stalled() bool {
	if d.early < stallEarly || d.grace <= 0 || d.length <= 0 {
		return false
	}
	early := float64(d.early) / d.grace.Seconds()
	counted := float64(d.counted) / d.length.Seconds()
	return counted*stallFactor < early
}

// judge sets the direction's rate and reason.
func (r *run) judge(ctx context.Context, res *dirResult, streams []*xstream) {
	var first error
	for _, st := range streams {
		res.perStream = append(res.perStream, st.bytes.Load())
		res.statuses = append(res.statuses, st.status)
		if first == nil && st.err != nil {
			first = st.err
		}
	}
	res.refused = refusalOf(first)
	switch {
	case r.budget.Load():
		res.reason = speed.ReasonDataBudget
	case ctx.Err() != nil:
		res.reason = speed.ReasonCancelled
	}
	if res.counted > 0 && res.length > 0 {
		v := float64(res.counted) * 8 / res.length.Seconds()
		res.rate = &v
	}
	if res.rate != nil && res.stalled() {
		res.rate, res.reason = nil, ReasonDeviceStalled
	}
	if res.rate == nil && res.reason == "" {
		res.reason = streamReason(first)
	}
	if lk := r.req.Link.SpeedBps; res.rate != nil && lk > 0 && *res.rate > float64(lk)*impossibleMargin {
		res.rate, res.reason = nil, speed.ReasonImpossibleResult
	}
}

func streamReason(err error) speed.Reason {
	if err == nil {
		return speed.ReasonNoData
	}
	if r := reasonOf(err); r != speed.ReasonServerTerminated {
		return r
	}
	return speed.ReasonStreamFailed
}

// uploadBlock is the run's one shared random block (upload only).
func (r *run) uploadBlock(down bool) ([]byte, error) {
	if down {
		return nil, nil
	}
	b := make([]byte, bufSize)
	return b, r.e.deps.Random(b)
}

// run repeats requests until ctx ends; a failure reconnects once after retryDelay; a redirect
// or a refusal ends the stream at once.
func (st *xstream) run(ctx context.Context) {
	fails := 0
	for ctx.Err() == nil {
		err := st.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			continue
		}
		if st.err == nil {
			st.err = err // the first failure is the stream's reason
		}
		fails++
		if r := reasonOf(err); fails >= maxStreamF || r == ReasonRedirectRefused || r == speed.ReasonServerRefused {
			return
		}
		if st.r.req.Clock.Sleep(ctx, retryDelay) != nil {
			return
		}
	}
}

// session is one connection: requests until the server closes it (nil) or a failure.
func (st *xstream) session(ctx context.Context) error {
	c, err := st.r.e.dial(ctx, st.r.req, st.ch.srv, st.ch.https)
	if err != nil {
		return err
	}
	defer c.close()
	for ctx.Err() == nil {
		again, err := st.request(ctx, c)
		if err != nil || !again {
			return err
		}
	}
	return nil
}

func (st *xstream) request(ctx context.Context, c *hconn) (bool, error) {
	if st.down {
		return st.download(ctx, c)
	}
	return st.upload(ctx, c)
}

func (st *xstream) count(n int) {
	if n <= 0 {
		return
	}
	st.bytes.Add(uint64(n)) // #nosec G115 -- n > 0
	st.total.Add(uint64(n)) // #nosec G115 -- n > 0
	st.r.account(n, st.down)
}

// download GETs garbage.php?ckSize=100 and counts its body; it says whether the connection can
// carry the next request.
func (st *xstream) download(ctx context.Context, c *hconn) (bool, error) {
	q, err := st.r.query()
	if err != nil {
		return false, err
	}
	s := st.ch.srv
	if err := c.send("GET", s.target(s.DL)+"?ckSize="+strconv.Itoa(ckSize)+"&r="+q, 0); err != nil {
		return false, err
	}
	h, err := c.head(ctx)
	st.status = h.Status
	if err != nil {
		return false, err
	}
	body := plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits())
	var got int64
	for {
		n, err := body.Read(st.buf)
		got += int64(n)
		st.count(n)
		if ctx.Err() != nil {
			// The budget or a cancel ended the window: no further read. Closing the
			// connection (conn.go) is asynchronous, and bytes already buffered would go on
			// being read and counted past the budget's bound until it lands.
			return false, ctx.Err()
		}
		if got > ckSize<<20+overAsked {
			return false, fail(speed.ReasonProtocolError, errors.New("body longer than asked"))
		}
		if errors.Is(err, io.EOF) {
			return !h.Close && (h.Chunked || h.ContentLength >= 0), nil
		}
		if err != nil {
			return false, err
		}
	}
}

// upload POSTs st.blob bytes (uploadBlob, less after a 413) of the shared block to empty.php; bytes count when Write
// returns. At the deadline the connection is closed without reading an answer.
func (st *xstream) upload(ctx context.Context, c *hconn) (bool, error) {
	q, err := st.r.query()
	if err != nil {
		return false, err
	}
	s := st.ch.srv
	if err := c.send("POST", s.target(s.UL)+"?r="+q, int64(st.blob)); err != nil {
		return false, err
	}
	for left := st.blob; left > 0; {
		n, err := c.conn.Write(st.block[:min(left, len(st.block))])
		st.count(n)
		left -= n
		if err != nil {
			return false, err
		}
		if ctx.Err() != nil {
			return false, ctx.Err() // the budget or a cancel: no further write
		}
	}
	h, err := c.head(ctx)
	st.status = h.Status
	if h.Status == statusTooLarge && st.blob > minUploadBlob {
		// PERF: a server with a smaller body limit (nginx client_max_body_size; Clouvider
		// Amsterdam answered 413 to 20 MiB) gets a quarter of the body on a new connection,
		// down to minUploadBlob, instead of ending the stream
		st.blob = max(st.blob/4, minUploadBlob)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !h.Close, st.r.drain(c, h, 4<<10)
}

// eofOK turns io.EOF into nil.
func eofOK(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// statusTooLarge is HTTP 413 (net/http's StatusRequestEntityTooLarge; the router build links no
// net/http, RTPARITY).
const statusTooLarge = 413
