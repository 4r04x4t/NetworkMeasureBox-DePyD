// Package tlsdial opens the Telegram bot's one kind of connection (package RT-BOT-1, brief D1,
// D5, D6, B-R12): TLS 1.2 or newer to api.telegram.org, port 443, with the certificate checked
// against pinned roots and the name checked. It is the only package of the module that imports
// crypto/tls and crypto/x509, and only cmd/nmb-bot links it; nmbd links none of it.
//
// There is no option that turns a check off, no proxy, no redirect and no other host or port:
// the host and the port are constants, and the dial function gets them from here.
package tlsdial

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed" // the pinned root
	"encoding/pem"
	"errors"
	"net"

	"nmb/internal/clock"
)

// The one server.
const (
	Host = "api.telegram.org"
	Port = "443"
)

// builtin is the pinned root, PEM: "Go Daddy Root Certificate Authority - G2" (valid to
// 2037-12-31), taken from the CA's own repository (certs.godaddy.com/repository/gdroot-g2.crt,
// 2026-11-30) and equal byte for byte to the copy in Debian's ca-certificates. The chain of
// api.telegram.org seen on 2026-11-30 ends in "GoDaddy TLS Root CA - R1" cross-signed by this
// root (brief D5); R1's self-signed form is not pinned (not found in the repository then).
//
//go:embed roots.pem
var builtin []byte

// BuiltinSHA256 is the SHA-256 of the pinned root's DER form.
const BuiltinSHA256 = "45140b3247eb9cc8c5b4f0d7b53091f73292089e6e5a63e2749dd3aca9198eda"

// Limits of the optional roots file /etc/nmb/bot-roots.pem, which replaces the built-in set
// when Telegram changes its CA (brief D5).
const (
	MaxRootsBytes = 16 << 10
	MaxRoots      = 4
)

// Code says why no connection was made. Codes are data; the error's text is its code and
// nothing of the peer, the certificate or the system.
type Code string

// The codes.
const (
	// CodeOffline: no address or no TCP connection.
	CodeOffline Code = "offline"
	// CodeUntrusted: the certificate is not under a pinned root, not for the name, or not
	// valid at the clock's time.
	CodeUntrusted Code = "tls_untrusted"
	// CodeTLS: the handshake failed for another reason (no TLS at the other end, an old
	// protocol version, a cut connection).
	CodeTLS Code = "tls_failed"
	// CodeRoots: the roots file is not 1 to 4 CA certificates in PEM.
	CodeRoots Code = "roots_refused"
)

// Error is a refused dial.
type Error struct{ Code Code }

func (e *Error) Error() string { return "tlsdial: " + string(e.Code) }

// CodeOf is the code of err, or CodeTLS for an error that is not this package's.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeTLS
}

// TCPDial opens the TCP connection to address ("host:port").
type TCPDial func(ctx context.Context, address string) (net.Conn, error)

// Roots is the set of pinned roots: the built-in one, or the certificates of override (the
// content of the optional roots file) in its place. It returns how many certificates the set
// has. Anything in override but 1 to MaxRoots CA certificates in PEM is refused whole.
func Roots(override []byte) (*x509.CertPool, int, error) {
	data := builtin
	if override != nil {
		data = override
	}
	if len(data) > MaxRootsBytes {
		return nil, 0, &Error{Code: CodeRoots}
	}
	pool, n := x509.NewCertPool(), 0
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			if len(trimSpace(rest)) != 0 {
				return nil, 0, &Error{Code: CodeRoots}
			}
			break
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if block.Type != "CERTIFICATE" || err != nil || !cert.IsCA || n == MaxRoots {
			return nil, 0, &Error{Code: CodeRoots}
		}
		pool.AddCert(cert)
		n++
	}
	if n == 0 {
		return nil, 0, &Error{Code: CodeRoots}
	}
	return pool, n, nil
}

// trimSpace drops ASCII white space at both ends.
func trimSpace(b []byte) []byte {
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
	for len(b) > 0 && isSpace(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && isSpace(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

// Dialer makes verified connections to the one server.
type Dialer struct {
	clk   clock.Clock
	roots *x509.CertPool
	dial  TCPDial
}

// New makes a dialer: clk gives the time certificates are judged at, roots is the pinned set
// (Roots), dial opens the TCP connection (SystemDial on the router).
func New(clk clock.Clock, roots *x509.CertPool, dial TCPDial) (*Dialer, error) {
	if clk == nil || roots == nil || dial == nil {
		return nil, &Error{Code: CodeRoots}
	}
	return &Dialer{clk: clk, roots: roots, dial: dial}, nil
}

// config is the one TLS configuration. It has no field that skips a check.
func (d *Dialer) config() *tls.Config {
	return &tls.Config{
		ServerName: Host,
		RootCAs:    d.roots,
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		Time:       d.clk.Wall,
	}
}

// Dial connects to Host:Port and completes the handshake within ctx. The connection it returns
// has a verified certificate for Host under a pinned root.
func (d *Dialer) Dial(ctx context.Context) (net.Conn, error) {
	raw, err := d.dial(ctx, net.JoinHostPort(Host, Port))
	if err != nil {
		return nil, &Error{Code: CodeOffline}
	}
	conn := tls.Client(raw, d.config())
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, &Error{Code: handshakeCode(err)}
	}
	return conn, nil
}

// handshakeCode tells a certificate that is not trusted from every other failure.
func handshakeCode(err error) Code {
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	if errors.As(err, &verify) || errors.As(err, &authority) || errors.As(err, &invalid) || errors.As(err, &host) {
		return CodeUntrusted
	}
	return CodeTLS
}

// SystemDial is the router's TCP dial: Go's own resolver over the system's resolver file and a
// plain connection. It reads no proxy setting; a forged address gains nothing, as the
// certificate and the name decide (brief D6).
func SystemDial() TCPDial {
	d := &net.Dialer{Resolver: &net.Resolver{PreferGo: true}}
	return func(ctx context.Context, address string) (net.Conn, error) {
		return d.DialContext(ctx, "tcp", address)
	}
}
