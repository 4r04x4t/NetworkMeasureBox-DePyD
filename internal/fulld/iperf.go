//go:build !router

package fulld

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/routerd"
	"nmb/internal/web/api/iperf"
	"nmb/internal/web/server"
)

// iperfBound covers nmb-iperf3's answer: opening its port and one report to netd (5 s).
const iperfBound = 8 * time.Second

// iperfArea registers iperf.server.* over nmb-iperf3's control socket (package G3c). nmbd holds
// no right: the socket admits nmbd by SO_PEERCRED and the server decides.
func iperfArea(clk clock.Clock) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := iperf.New(func(ctx context.Context, r ctlproto.Request) (ctlproto.Reply, error) {
			return ctlproto.Call(ctx, ctlproto.SocketPath, r, clk.Wall().Add(iperfBound))
		}, p.Audit)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
