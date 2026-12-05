//go:build !router

package cloudflare

import (
	"context"
	"errors"
	"io"
	"strconv"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// readerSize is the bufio size of a connection: above the longest head line.
const readerSize = 4 << 10

// Paths of the protocol (brief 3.2); the only host is Deps.Host.
const (
	pathDown  = "/__down?bytes="
	pathUp    = "/__up"
	pathTrace = "/cdn-cgi/trace"
)

// send writes a request head: the agent from C-05, and the two page headers above.
func (c *tconn) send(method, target string, length int64) error {
	ct := ""
	if length > 0 {
		ct = "application/octet-stream"
	}
	return plainhttp.WriteRequest(c.tls, plainhttp.Request{Method: method, Host: c.r.e.d.Host, Target: target,
		UserAgent: c.r.e.d.UserAgent, ContentLength: length, ContentType: ct, Referer: referer, Origin: origin})
}

// head reads a response head within headTimeout; a refusal stops the run (M06-R4) and is
// returned as an error; any other status but 200 is a stream error.
func (c *tconn) head(ctx context.Context, phase string) (head, error) {
	hctx, cancel := c.r.req.Clock.WithTimeout(ctx, headTimeout)
	defer cancel()
	stop := context.AfterFunc(hctx, func() { unblock(c.raw) })
	h, err := readHead(c.br)
	if !stop() {
		if ctx.Err() != nil {
			return h, ctx.Err()
		}
		return h, fail(speed.ReasonTimeout, errors.New("no response head in time"))
	}
	if err != nil {
		return h, err
	}
	if h.refusal() {
		ref := &speed.Refused{Service: Code + ":" + c.r.e.d.Host, Phase: phase, Code: int32(h.ph.Status), // #nosec G115 -- 100..599
			RetryAfter: retryAfter(h.fields["retry-after"], c.r.req.Clock.Wall())}
		c.r.refuse(ref)
		return h, fail(speed.ReasonServerRefused, errors.New("refused"))
	}
	if h.ph.Status != 200 {
		return h, fail(speed.ReasonServerError, errors.New("status "+strconv.Itoa(h.ph.Status)))
	}
	return h, nil
}

// drain reads a small body (at most limit bytes) into buf and returns what fit.
func (c *tconn) drain(h head, buf []byte, limit int) ([]byte, error) {
	body := plainhttp.NewBody(c.br, h.ph, plainhttp.DefaultLimits())
	got := 0
	for {
		n, err := body.Read(buf[got:min(len(buf), limit)])
		got += n
		if errors.Is(err, io.EOF) {
			return buf[:got], nil
		}
		if err != nil {
			return buf[:got], err
		}
		if got >= limit {
			return buf[:got], fail(speed.ReasonProtocolError, errors.New("body too long"))
		}
	}
}
