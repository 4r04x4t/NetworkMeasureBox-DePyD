//go:build !linux

package netx

import (
	"context"
	"errors"
	"net"
)

// DialDirect is Linux's (direct_linux.go); elsewhere it refuses.
func (Dialer) DialDirect(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("netx: the direct dialer needs Linux")
}
