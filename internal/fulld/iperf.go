//go:build !router

package fulld

import (
	"context"
	"path/filepath"
	"time"

	"nmb/internal/clock"
	"nmb/internal/iperfpub"
	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/netx"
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

// iperfBestFile is the "best server" switch of the iPerf3 schedule in nmbd's state folder.
const iperfBestFile = "iperf-best"

// bestPicker is the public iPerf3 server list with its probe (package MISCGAPS a): the
// bundled list, direct TCP connects timed on the monotonic clock. nil when the bundled list
// cannot be read (a build fault the tests catch).
func (p Places) bestPicker(clk clock.Clock) *iperfpub.Picker {
	list, err := iperfpub.Bundled()
	if err != nil || len(list) == 0 {
		return nil
	}
	return &iperfpub.Picker{Path: filepath.Join(p.StateRoot, iperfBestFile), List: list,
		Prober: iperfpub.Prober{Clock: clk, Connect: tcpConnector(clk)}}
}

// tcpConnector opens and closes one connection and gives the handshake's time on clk's
// monotonic clock.
func tcpConnector(clk clock.Clock) func(ctx context.Context, addr string) (time.Duration, error) {
	return func(ctx context.Context, addr string) (time.Duration, error) {
		start := clk.Mono()
		c, err := netx.Dialer{}.DialDirect(ctx, "tcp", addr)
		if err != nil {
			return 0, err
		}
		took := clk.Mono().Sub(start)
		return took, c.Close()
	}
}

// iperfPublicArea registers iperf.public.* (the public list, its probe, the best-server switch).
func (p Places) iperfPublicArea() area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := iperf.NewPublic(p.bestPicker(gp.Clock), gp.Audit)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
