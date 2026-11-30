//go:build router

package librespeed

import (
	"context"
	"errors"
	"net"
)

// tlsAvailable: the router build links no crypto/tls (RT-SPD-2 FIX-oom); only plain-HTTP servers
// are candidates.
const tlsAvailable = false

// RootPool is empty in the router build (no crypto/x509).
type RootPool = *struct{}

func (e *Engine) wrapTLS(context.Context, net.Conn, string) (net.Conn, string, error) {
	return nil, "", errors.New("no TLS in the router build")
}
