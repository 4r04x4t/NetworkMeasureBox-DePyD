//go:build !router

package cloudflare

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"time"

	"nmb/internal/speed"
)

// RootPool is the type of Deps.Roots.
type RootPool = *x509.CertPool

// failure is a failed step with its reason code.
type failure struct {
	reason speed.Reason
	err    error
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
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return speed.ReasonCancelled
	}
	return speed.ReasonStreamFailed
}

// resolve looks the host up once (M06-R2) and picks the run's one address (M06-R1).
func (r *run) resolve(ctx context.Context) speed.Reason {
	look := r.e.d.Resolve
	if look == nil {
		look = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	addrs, err := look(ctx, r.e.d.Host)
	if err != nil {
		return speed.ReasonDNSFailed
	}
	a, ok := pickAddr(addrs, r.e.d.IPVersion)
	if !ok {
		return speed.ReasonDNSFailed
	}
	r.addr = a
	r.rec.Address = a.String()
	return ""
}

// pickAddr is the first address of the asked family; without a request IPv4 first, then IPv6
// (an IPv6-only answer). Never a fall-over from an asked family to the other.
func pickAddr(addrs []netip.Addr, family int) (netip.Addr, bool) {
	want := []int{family}
	if family == 0 {
		want = []int{4, 6}
	}
	for _, f := range want {
		for _, a := range addrs {
			a = a.Unmap()
			if (f == 4 && a.Is4()) || (f == 6 && a.Is6()) {
				return a, true
			}
		}
	}
	return netip.Addr{}, false
}

// target is the run's address and port as Dial takes it.
func (r *run) target() string { return net.JoinHostPort(r.addr.String(), strconv.Itoa(port)) }

// wire counts the bytes below TLS (handshake and record overhead included).
type wire struct {
	net.Conn
	read, written atomic.Uint64
	r             *run
}

func (w *wire) Read(p []byte) (int, error) {
	n, err := w.Conn.Read(p)
	if n > 0 {
		w.read.Add(uint64(n))  // #nosec G115 -- n > 0
		w.r.live(uint64(n), 0) // #nosec G115 -- n > 0
	}
	return n, err
}

func (w *wire) Write(p []byte) (int, error) {
	n, err := w.Conn.Write(p)
	if n > 0 {
		w.written.Add(uint64(n)) // #nosec G115 -- n > 0
		w.r.live(0, uint64(n))   // #nosec G115 -- n > 0
	}
	return n, err
}

// tconn is one TLS connection of a stream.
type tconn struct {
	raw  net.Conn // as Dial returned it (TCP_INFO)
	w    *wire
	tls  *tls.Conn
	br   *bufio.Reader
	stop func() bool
	r    *run
	done atomic.Bool
}

// dialTCP opens a bound TCP connection to the run's address (F-04d Dial: bound before connect).
func (r *run) dialTCP(ctx context.Context) (net.Conn, error) {
	cctx, cancel := r.req.Clock.WithTimeout(ctx, connectTimeout)
	defer cancel()
	c, err := r.req.Dial(cctx, "tcp", r.target())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fail(ReasonConnectFailed, err)
	}
	return c, nil
}

// open dials and runs a verified TLS handshake; the connection closes when ctx ends.
func (r *run) open(ctx context.Context) (*tconn, error) {
	raw, err := r.dialTCP(ctx)
	if err != nil {
		return nil, err
	}
	c := &tconn{raw: raw, w: &wire{Conn: raw, r: r}, r: r}
	c.stop = context.AfterFunc(ctx, func() { unblock(raw) })
	cfg, err := r.tlsConfig()
	if err != nil {
		c.close()
		return nil, err
	}
	c.tls = tls.Client(c.w, cfg)
	hctx, cancel := r.req.Clock.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := c.tls.HandshakeContext(hctx); err != nil {
		c.close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fail(ReasonTLSFailed, err)
	}
	r.noteTLS(c.tls.ConnectionState())
	c.br = bufio.NewReaderSize(c.tls, readerSize)
	return c, nil
}

// tlsConfig: verification always on, system roots found at run time, TLS 1.2 minimum, ALPN
// http/1.1 only, full-size records (brief 4.2 step 4, 10).
func (r *run) tlsConfig() (*tls.Config, error) {
	roots := r.e.d.Roots
	if roots == nil {
		var err error
		if roots, err = x509.SystemCertPool(); err != nil {
			return nil, fail(ReasonTLSRootsMissing, err)
		}
	}
	return &tls.Config{ServerName: r.e.d.Host, RootCAs: roots, MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"}, DynamicRecordSizingDisabled: true}, nil
}

// close reads the socket's counters for the byte count (M06-R7) and closes it, once.
func (c *tconn) close() {
	if c.done.Swap(true) {
		return
	}
	c.stop()
	c.r.closed(c.raw, c.w.read.Load(), c.w.written.Load())
	_ = c.raw.Close()
}

// unblock ends every blocked read and write of c at once without closing it, so that its
// TCP_INFO can still be read before the close (brief 4.2 steps 4, 7; M06-R10). A deadline in
// the past is the only way net.Conn offers; it is not a time measurement.
func unblock(c net.Conn) { _ = c.SetDeadline(time.Unix(1, 0)) }
