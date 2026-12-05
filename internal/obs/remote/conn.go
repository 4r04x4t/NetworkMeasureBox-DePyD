package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"nmb/internal/clock"
)

// Time limits of the transport, on the Clock (brief 3.5.5).
const (
	ConnectTimeout = 5 * time.Second
	WriteTimeout   = 15 * time.Second
)

// Dialer opens the outward connection (net.Dialer in production; the tests dial loopback).
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// tlsSuites are the TLS 1.2 suites offered: ECDHE with an AEAD only. RFC 5425's mandatory
// TLS_RSA_WITH_AES_128_CBC_SHA is not offered (no forward secrecy); TLS 1.3 chooses its own.
func tlsSuites() []uint16 {
	return []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256}
}

// countingConn counts the bytes written under the TLS layer, so a record's end offset is in
// wire bytes, the unit of SIOCOUTQ (brief 3.5.7).
type countingConn struct {
	net.Conn
	n atomic.Int64
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.n.Add(int64(n))
	return n, err
}

// conn is one open connection to the target.
type conn struct {
	w      net.Conn // where frames go: the TLS connection, or the socket itself
	wire   *countingConn
	tcp    syscall.Conn // the TCP socket under it, for SIOCOUTQ; nil for UDP
	isUDP  bool
	broken atomic.Bool
}

// errBroken is a connection the peer closed or reset.
var errBroken = errors.New("remote: the connection ended")

// watch reads the stream connection until it ends (a syslog receiver sends nothing), so a peer
// that closed or reset it is seen even while nothing is written; then the writer reconnects and
// resends the unconfirmed audit records.
func (c *conn) watch(poke func()) {
	if c.isUDP {
		return
	}
	go func() {
		_, _ = io.Copy(io.Discard, c.w)
		c.broken.Store(true)
		poke()
	}()
}

func (c *conn) close() { _ = c.w.Close() }

// written is the count of wire bytes written since the connection opened.
func (c *conn) written() int64 { return c.wire.n.Load() }

// errTLSVerify marks a refused certificate (status tls_verify_failed; never retried in plain).
var errTLSVerify = errors.New("remote: the target's certificate was refused")

// dial opens the transport within ConnectTimeout: UDP or TCP, and for TLS the handshake with the
// certificate verified against roots (nil: the system trust store) for the host name, or for the
// IP literal as an IP SAN, at TLS 1.2 or later.
func dial(ctx context.Context, clk clock.Clock, d Dialer, t Target, roots *x509.CertPool) (*conn, error) {
	ctx, cancel := clk.WithTimeout(ctx, ConnectTimeout)
	defer cancel()
	network := "tcp"
	if t.Kind == KindUDP {
		network = "udp"
	}
	raw, err := d.DialContext(ctx, network, t.Address())
	if err != nil {
		return nil, err
	}
	c := &conn{wire: &countingConn{Conn: raw}, isUDP: t.Kind == KindUDP}
	if sc, ok := raw.(syscall.Conn); ok && !c.isUDP {
		c.tcp = sc
	}
	c.w = c.wire
	if t.Kind != KindTLS {
		return c, nil
	}
	cfg := &tls.Config{ServerName: t.Host, RootCAs: roots, MinVersion: tls.VersionTLS12,
		CipherSuites: tlsSuites(), Time: clk.Wall}
	tc := tls.Client(c.wire, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		var ve *tls.CertificateVerificationError
		if errors.As(err, &ve) {
			return nil, errTLSVerify
		}
		return nil, err
	}
	c.w = tc
	return c, nil
}

// write writes one frame; a write that does not end within limit (WriteTimeout) closes the connection
// (a pipe or socket write cannot be cancelled otherwise).
func (c *conn) write(clk clock.Clock, frame []byte, limit time.Duration) error {
	stop := clk.AfterFunc(limit, c.close)
	defer stop()
	_, err := c.w.Write(frame)
	return err
}

// outq is the socket's count of bytes the peer has not acknowledged: ioctl(SIOCOUTQ), which
// Linux's tcp_ioctl answers as write_seq − snd_una (sent or not, not yet acknowledged; the
// unsent-only count is SIOCOUTQNSD). syscall.TIOCOUTQ is the same number (0x5411, 0x7472 on MIPS).
func outq(c *conn) (int64, error) {
	if c.tcp == nil {
		return 0, errors.New("remote: no TCP socket")
	}
	rc, err := c.tcp.SyscallConn()
	if err != nil {
		return 0, err
	}
	var n int32
	var ierr error
	cerr := rc.Control(func(fd uintptr) {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCOUTQ),
			uintptr(unsafe.Pointer(&n))) // #nosec G103 -- the ioctl's int out parameter
		if e != 0 {
			ierr = e
		}
	})
	if cerr != nil {
		return 0, cerr
	}
	return int64(n), ierr
}
