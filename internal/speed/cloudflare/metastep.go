//go:build !router

package cloudflare

import (
	"net/netip"

	"context"

	"nmb/internal/speed"
)

// meta opens the first connection, asks __down?bytes=0 (warm-up and metadata) and, only when
// colo is missing, /cdn-cgi/trace on the same connection (brief 4.1). The time to first byte
// minus the server time is Cloudflare's latency figure, raw record only (D3). The connection is
// closed: the phases open their own, in parallel.
func (r *run) meta(ctx context.Context) speed.Reason {
	c, err := r.open(ctx)
	if err != nil {
		return reasonOf(err)
	}
	defer c.close()
	start := r.req.Clock.Mono()
	if err := c.send("GET", pathDown+"0", 0); err != nil {
		return speed.ReasonServerUnreachable
	}
	h, err := c.head(ctx, "metadata")
	ttfb := r.req.Clock.Mono().Sub(start)
	if err != nil {
		return reasonOf(err)
	}
	buf := make([]byte, maxTrace)
	if _, err := c.drain(h, buf, maxTrace); err != nil {
		return reasonOf(err)
	}
	m, t := parseMeta(h), parseTiming(h.timing)
	if m.Colo == "" {
		m.Colo, m.ClientIP = r.trace(ctx, c, buf, m)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rec.setMeta(m)
	r.rec.EdgeL4 = t.L4
	if t.ServerMs != nil {
		v := max(ms(ttfb)-*t.ServerMs, 0)
		r.rec.LatencyHTTPMs = &v
	}
	return ""
}

// trace asks /cdn-cgi/trace on c; a failure keeps what the headers said.
func (r *run) trace(ctx context.Context, c *tconn, buf []byte, m meta) (string, netip.Addr) {
	if c.send("GET", pathTrace, 0) != nil {
		return m.Colo, m.ClientIP
	}
	h, err := c.head(ctx, "trace")
	if err != nil {
		return m.Colo, m.ClientIP
	}
	body, err := c.drain(h, buf, maxTrace)
	if err != nil {
		return m.Colo, m.ClientIP
	}
	r.rec.TraceUsed = true
	col, addr := parseTrace(body)
	if !addr.IsValid() {
		addr = m.ClientIP
	}
	return col, addr
}
