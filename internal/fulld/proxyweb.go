//go:build !router

package fulld

import (
	"context"
	"crypto/rand"
	"time"

	"nmb/internal/clock"
	"nmb/internal/proxy"
	"nmb/internal/routerd"
	"nmb/internal/web/api/proxyweb"
	"nmb/internal/web/server"
)

// proxyBound covers one control call to nmb-proxy.
const proxyBound = 3 * time.Second

// proxyArea registers the forward proxy's area over nmb-proxy's control socket (brief N-11p).
func proxyArea(clk clock.Clock) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := proxyweb.New(proxyweb.Deps{Rand: rand.Reader, Audit: p.Audit,
			Call: func(ctx context.Context, r proxy.CtlRequest) (proxy.CtlReply, error) {
				return proxy.CallCtl(ctx, proxy.SocketPath, r, clk.Wall().Add(proxyBound))
			}})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
