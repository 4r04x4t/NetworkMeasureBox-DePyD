//go:build !router

package fulld

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/landev"
	"nmb/internal/netdsvc"
	"nmb/internal/netx"
	"nmb/internal/routerd"
	"nmb/internal/upnpwan"
	"nmb/internal/web/api/liveqos"
	"nmb/internal/web/server"
)

func liveQoSArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, _ routerd.GeneralParts) error {
		src := netx.SystemSources()
		wan := &upnpwan.Reader{Clock: clk, Route: readProcRoute}
		a, err := liveqos.New(liveqos.Deps{
			Clock: clk,
			MeasuringLink: func(ctx context.Context) string {
				if st, err := netdsvc.Read(ctx, dial, clk); err == nil && st.Measuring.Link != "" {
					return st.Measuring.Link
				}
				if rt, err := netx.DefaultRoute4(src); err == nil {
					return rt.Link
				}
				return ""
			},
			Counters: func(link string) (netx.Counters, error) { return netx.LinkCounters(src, link) },
			WANBytes: wan.Bytes,
			Clients: func(ctx context.Context) (landev.List, error) {
				return netdsvc.CallLAN(ctx, dial, clk, netdsvc.OpLANDevices)
			},
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
