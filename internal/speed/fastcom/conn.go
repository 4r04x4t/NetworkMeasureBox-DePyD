//go:build !router

package fastcom

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// Reason codes of this engine (brief M-07 3.10; proposals for F-04b's list, B3).
const (
	ReasonPageUnreachable speed.Reason = "fastcom_page_unreachable"
	ReasonTokenMissing    speed.Reason = "fastcom_token_missing" // #nosec G101 -- a reason code, not a credential
	ReasonRefused         speed.Reason = "fastcom_refused"
	ReasonAPIError        speed.Reason = "fastcom_api_error"
	ReasonNoServers       speed.Reason = "fastcom_no_servers"
	ReasonNoData          speed.Reason = "fastcom_no_data"
	ReasonNoSamples       speed.Reason = "no_samples"
	ReasonTLSFailed       speed.Reason = "tls_failed"
	reasonUnauthorized    speed.Reason = "fastcom_unauthorized" // internal: a 401, judged by discover
	reasonPeerRefused     speed.Reason = "fastcom_peer_not_public"
)

// failure is a failed step with its reason and, for a refusal, the pause request.
type failure struct {
	reason  speed.Reason
	refused *speed.Refused
	err     error
}

func (f *failure) Error() string { return string(f.reason) + ": " + f.err.Error() }
func (f *failure) Unwrap() error { return f.err }

func fail(r speed.Reason, err error) error { return &failure{reason: r, err: err} }

func reasonOf(err error) speed.Reason {
	var f *failure
	switch {
	case err == nil:
		return ""
	case errors.As(err, &f):
		return f.reason
	case errors.Is(err, plainhttp.ErrProtocol):
		return speed.ReasonProtocolError
	case errors.Is(err, context.DeadlineExceeded):
		return speed.ReasonTimeout
	case errors.Is(err, context.Canceled):
		return speed.ReasonCancelled
	}
	return speed.ReasonServerTerminated
}

func refusalOf(err error) *speed.Refused {
	var f *failure
	if errors.As(err, &f) {
		return f.refused
	}
	return nil
}

// run is the state of one Run.
type run struct {
	e       *Engine
	req     *speed.Request
	ctx     context.Context
	cancel  context.CancelFunc
	down    atomic.Uint64
	up      atomic.Uint64
	budget  atomic.Bool
	mu      sync.Mutex
	refused *speed.Refused
	peers   []netip.Addr
	locals  []netip.Addr
	rec     record
}

func newRun(ctx context.Context, e *Engine, req *speed.Request) *run {
	r := &run{e: e, req: req}
	r.ctx, r.cancel = context.WithCancel(ctx)
	return r
}

// refuse keeps the first refusal and stops the whole run (brief 3.10: never a lower speed).
func (r *run) refuse(ref *speed.Refused) {
	r.mu.Lock()
	if r.refused == nil {
		r.refused = ref
	}
	r.mu.Unlock()
	r.e.dropToken()
	r.e.log("fastcom_refused")
	r.cancel()
}

// stopped: a refusal, the budget or the caller ended the run.
func (r *run) stopped() bool { return r.ctx.Err() != nil }

func (r *run) stopReason() speed.Reason {
	r.mu.Lock()
	refused := r.refused != nil
	r.mu.Unlock()
	switch {
	case refused:
		return ReasonRefused
	case r.budget.Load():
		return speed.ReasonDataBudget
	}
	return speed.ReasonCancelled
}

// account adds n payload bytes and stops the run at the budget.
func (r *run) account(n int, down bool) {
	if n <= 0 {
		return
	}
	if down {
		r.down.Add(uint64(n)) // #nosec G115 -- n > 0
	} else {
		r.up.Add(uint64(n)) // #nosec G115 -- n > 0
	}
	u := r.usage()
	if r.req.Meter != nil {
		r.req.Meter.Store(u)
	}
	b := r.req.Budget
	if !b.Unlimited && u.BytesDown+u.BytesUp >= b.MaxBytes && !r.budget.Swap(true) {
		r.cancel()
	}
}

func (r *run) usage() speed.Usage { return speed.Usage{BytesDown: r.down.Load(), BytesUp: r.up.Load()} }

// countConn counts the bytes written and read on the TCP connection (TLS records included).
type countConn struct {
	net.Conn
	written atomic.Uint64
}

func (c *countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.written.Add(uint64(max(n, 0))) // #nosec G115 -- n >= 0
	return n, err
}

// hconn is one HTTP/1.1 connection to a host.
type hconn struct {
	raw     *countConn
	conn    net.Conn
	br      *bufio.Reader
	host    string
	stop    func() bool
	peer    netip.Addr
	dialed  time.Duration // TCP connect time
	ackOK   bool          // upload: SIOCOUTQ was read on this connection (xstream.mu)
	lastAck uint64        // upload: the acknowledged bytes last read (xstream.mu)
}

// endpoint is where a connection goes.
type endpoint struct {
	host  string
	port  uint16
	https bool
}

// dial opens a connection: bound dial (the runner's), a public peer only, TLS verified when
// https. Every read and write ends when ctx ends (the connection is closed then); linger0
// makes that close abortive (upload: unsent data dropped, brief 3.8).
func (r *run) dial(ctx context.Context, ep endpoint, linger0 bool) (*hconn, error) {
	clk := r.req.Clock
	cctx, cancel := clk.WithTimeout(ctx, r.e.tm.connect)
	defer cancel()
	t0 := clk.Mono()
	nc, err := r.req.Dial(cctx, "tcp", net.JoinHostPort(ep.host, strconv.Itoa(int(ep.port))))
	if err != nil {
		return nil, fail(dialReason(ctx, cctx), err)
	}
	c := &hconn{raw: &countConn{Conn: nc}, host: ep.host, dialed: clk.Mono().Sub(t0)}
	c.stop = context.AfterFunc(ctx, func() { closeConn(nc, linger0) })
	c.peer = addrOf(nc.RemoteAddr())
	if !r.e.peerOK(c.peer) {
		c.close()
		return nil, fail(reasonPeerRefused, errors.New("peer address not public"))
	}
	r.notePeer(c.peer, addrOf(nc.LocalAddr()))
	c.conn = c.raw
	if ep.https {
		tc := tls.Client(c.raw, r.tlsConfig(ep.host))
		if err := tc.HandshakeContext(cctx); err != nil {
			c.close()
			return nil, fail(ReasonTLSFailed, err)
		}
		c.conn = tc
	}
	c.br = bufio.NewReaderSize(c.conn, plainhttp.ReaderSize)
	return c, nil
}

// tlsConfig verifies the certificate against the system roots (or the test CA) and host.
func (r *run) tlsConfig(host string) *tls.Config {
	var roots *x509.CertPool = r.e.deps.Roots
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: roots,
		NextProtos: []string{"http/1.1"}}
}

func closeConn(nc net.Conn, linger0 bool) {
	if tc, ok := nc.(*net.TCPConn); ok && linger0 {
		_ = tc.SetLinger(0)
	}
	_ = nc.Close()
}

func addrOf(a net.Addr) netip.Addr {
	if ta, ok := a.(*net.TCPAddr); ok {
		if ap := ta.AddrPort(); ap.IsValid() {
			return ap.Addr().Unmap()
		}
	}
	return netip.Addr{}
}

func (r *run) notePeer(peer, local netip.Addr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if local.IsValid() && len(r.locals) < 8 && !containsAddr(r.locals, local) {
		r.locals = append(r.locals, local)
	}
	if len(r.peers) < 64 && !containsAddr(r.peers, peer) {
		r.peers = append(r.peers, peer)
	}
}

func containsAddr(s []netip.Addr, a netip.Addr) bool {
	for _, x := range s {
		if x == a {
			return true
		}
	}
	return false
}

func dialReason(parent, op context.Context) speed.Reason {
	switch {
	case errors.Is(parent.Err(), context.Canceled):
		return speed.ReasonCancelled
	case op.Err() != nil:
		return speed.ReasonTimeout
	}
	return speed.ReasonServerUnreachable
}

func (c *hconn) close() {
	c.stop()
	_ = c.raw.Close()
}

// send writes one request head (own User-Agent only; no Origin or Referer, D1/D5).
func (r *run) send(c *hconn, method, target string, length int64) error {
	ct := ""
	if length > 0 {
		ct = "application/octet-stream"
	}
	err := plainhttp.WriteRequest(c.conn, plainhttp.Request{Method: method, Host: c.host, Target: target,
		UserAgent: r.e.deps.Version, ContentLength: length, ContentType: ct})
	if errors.Is(err, plainhttp.ErrProtocol) {
		return fail(speed.ReasonProtocolError, err)
	}
	return err
}

// head reads a response head within limit and judges its status: 2xx passes; 403 and 429 are
// refusals (Retry-After in seconds kept exactly; anything else gives the standard pause); 401
// is told apart for discover; every other status is a server error.
func (r *run) head(ctx context.Context, c *hconn, limit time.Duration) (plainhttp.Head, error) {
	hctx, cancel := r.req.Clock.WithTimeout(ctx, limit)
	defer cancel()
	stop := context.AfterFunc(hctx, func() { _ = c.raw.Close() })
	h, err := plainhttp.ReadHead(c.br, plainhttp.DefaultLimits())
	if !stop() {
		return h, fail(dialReason(ctx, hctx), errors.New("no response head in time"))
	}
	if err != nil {
		return h, err
	}
	return h, statusError(h, c.host)
}

func statusError(h plainhttp.Head, host string) error {
	switch {
	case h.Status >= 200 && h.Status < 300:
		return nil
	case h.Status == 403 || h.Status == 429:
		ref := &speed.Refused{Service: "fastcom:" + host, Phase: "http", Code: int32(h.Status)} // #nosec G115 -- 3 digits
		if h.RetryAfter >= 0 {
			ref.RetryAfter = retryAfter(h.RetryAfter)
		}
		return &failure{reason: ReasonRefused, refused: ref, err: errors.New("refused")}
	case h.Status == 401:
		return fail(reasonUnauthorized, errors.New("unauthorized"))
	}
	return fail(speed.ReasonServerError, errors.New("status "+strconv.Itoa(h.Status)))
}

// retryAfter is delay-seconds as a duration, never shortened: a value too large for a
// Duration is held as the longest one (D8, no upper cut).
func retryAfter(sec int64) time.Duration {
	const maxSec = int64(1<<63-1) / int64(time.Second)
	if sec > maxSec {
		return time.Duration(1<<63 - 1)
	}
	return time.Duration(sec) * time.Second
}

// readAll reads a body of at most limit bytes (F-M07-8: every answer bounded).
func readAll(c *hconn, h plainhttp.Head, limit int) ([]byte, error) {
	if h.ContentLength > int64(limit) {
		return nil, fail(speed.ReasonProtocolError, errors.New("answer over its size limit"))
	}
	body := plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits())
	out, err := io.ReadAll(io.LimitReader(body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(out) > limit {
		return nil, fail(speed.ReasonProtocolError, errors.New("answer over its size limit"))
	}
	return out, nil
}

// fetch GETs target from ep and returns its bounded body.
func (r *run) fetch(ctx context.Context, ep endpoint, target string, limit int) ([]byte, error) {
	c, err := r.dial(ctx, ep, false)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := r.send(c, "GET", target, 0); err != nil {
		return nil, err
	}
	h, err := r.head(ctx, c, r.e.tm.head)
	if err != nil {
		if ref := refusalOf(err); ref != nil {
			r.refuse(ref)
		}
		return nil, err
	}
	b, err := readAll(c, h, limit)
	r.account(len(b), true)
	return b, err
}
