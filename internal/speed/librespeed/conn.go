package librespeed

import (
	"bufio"
	"context"
	"errors"
	"net"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// Timeouts of one connection (brief M-17 3.7).
const (
	connectTimeout = 5 * time.Second
	headTimeout    = 5 * time.Second
)

// New reason codes of this engine (brief M-17 B3: proposals for F-04b's list).
const (
	ReasonTLSFailed       speed.Reason = "tls_failed"
	ReasonRedirectRefused speed.Reason = "redirect_refused"
	// ReasonDeviceStalled: the box stopped reading after the grace (dirResult.stalled); the
	// window's rate is the box's, not the line's, and is not kept (RTDONE).
	ReasonDeviceStalled speed.Reason = "device_stalled"
)

// failure is a failed step with its reason code and, for 429/503, the refusal.
type failure struct {
	reason  speed.Reason
	refused *speed.Refused
	err     error
}

func (f *failure) Error() string { return string(f.reason) + ": " + f.err.Error() }
func (f *failure) Unwrap() error { return f.err }

func fail(r speed.Reason, err error) error { return &failure{reason: r, err: err} }

// reasonOf is the reason code of err.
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

// hconn is one HTTP connection to a server.
type hconn struct {
	e      *Engine
	req    *speed.Request
	srv    Server
	https  bool
	conn   net.Conn
	br     *bufio.Reader
	host   string
	stop   func() bool
	peer   string
	tlsVer string
}

// dial opens a connection to srv (TLS when https). Every read and write of it ends when ctx
// ends: the connection is closed then (fake-clock safe; no wall deadlines).
func (e *Engine) dial(ctx context.Context, req *speed.Request, srv Server, https bool) (*hconn, error) {
	host, addr := srv.hostHeader(https)
	cctx, cancel := req.Clock.WithTimeout(ctx, connectTimeout)
	defer cancel()
	raw, err := req.Dial(cctx, "tcp", addr)
	if err != nil {
		return nil, fail(dialReason(ctx, cctx), err)
	}
	c := &hconn{e: e, req: req, srv: srv, https: https, conn: raw, host: host}
	c.stop = context.AfterFunc(ctx, func() { _ = raw.Close() })
	if ta, ok := raw.RemoteAddr().(*net.TCPAddr); ok {
		c.peer = ta.IP.String()
	}
	if https {
		tc, ver, err := e.wrapTLS(cctx, raw, srv.Host)
		if err != nil {
			c.close()
			return nil, fail(ReasonTLSFailed, err)
		}
		c.conn, c.tlsVer = tc, ver
	}
	c.br = bufio.NewReaderSize(c.conn, plainhttp.ReaderSize)
	return c, nil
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
	_ = c.conn.Close()
}

// send writes a request for target with an optional body length.
func (c *hconn) send(method, target string, length int64) error {
	err := plainhttp.WriteRequest(c.conn, plainhttp.Request{Method: method, Host: c.host, Target: target,
		UserAgent: c.e.deps.Version, ContentLength: length, ContentType: "application/octet-stream"})
	if errors.Is(err, plainhttp.ErrProtocol) {
		return fail(speed.ReasonProtocolError, err)
	}
	return err
}

// head reads a response head within headTimeout of ctx's clock and checks its status: 2xx
// passes, 3xx is a redirect error the caller judges, 429 and 503 with Retry-After are refusals.
func (c *hconn) head(ctx context.Context) (plainhttp.Head, error) {
	hctx, cancel := c.req.Clock.WithTimeout(ctx, headTimeout)
	defer cancel()
	stop := context.AfterFunc(hctx, func() { _ = c.conn.Close() })
	h, err := plainhttp.ReadHead(c.br, plainhttp.DefaultLimits())
	if !stop() {
		return h, fail(dialReason(ctx, hctx), errors.New("no response head in time"))
	}
	if err != nil {
		return h, err
	}
	return h, statusError(h, c.srv.Host)
}

// redirectError is a 3xx answer with its Location.
type redirectError struct{ location string }

func (r *redirectError) Error() string { return "redirect" }

func statusError(h plainhttp.Head, host string) error {
	switch {
	case h.Status >= 200 && h.Status < 300:
		return nil
	case h.Status >= 300 && h.Status < 400:
		return &failure{reason: ReasonRedirectRefused, err: &redirectError{location: h.Location}}
	case h.Status == 429 || (h.Status == 503 && h.RetryAfter >= 0):
		ref := &speed.Refused{Service: "librespeed:" + host, Phase: "http"}
		if h.RetryAfter >= 0 {
			ref.RetryAfter = time.Duration(h.RetryAfter) * time.Second
		}
		return &failure{reason: speed.ReasonServerRefused, refused: ref, err: errors.New("refused")}
	}
	return fail(speed.ReasonServerError, errors.New("error status"))
}
