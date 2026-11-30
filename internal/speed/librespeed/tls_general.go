//go:build !router

package librespeed

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
)

// tlsAvailable: the general build has crypto/tls (brief M-17 3.4).
const tlsAvailable = true

// RootPool is the certificate pool type of Deps.Roots.
type RootPool = *x509.CertPool

// wrapTLS runs a verified TLS 1.2+ handshake on conn: system roots unless Deps.Roots is given,
// SNI and the certificate name = host. There is no path that skips verification.
func (e *Engine) wrapTLS(ctx context.Context, conn net.Conn, host string) (net.Conn, string, error) {
	roots := e.deps.Roots
	if roots == nil {
		var err error
		if roots, err = x509.SystemCertPool(); err != nil {
			return nil, "", errors.New("no system certificate pool")
		}
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: roots,
		NextProtos: []string{"http/1.1"}})
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, "", err
	}
	return tc, tls.VersionName(tc.ConnectionState().Version), nil
}
