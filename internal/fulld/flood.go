//go:build !router

package fulld

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/web/api/flood"
	"nmb/internal/web/server"
)

// floodArea registers flood.* over nmb-netd's socket (package SEC-FLOOD): netd keeps and
// applies the settings; nmbd gains no capability and writes no firewall.
func floodArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := flood.New(flood.Deps{
			Read: func(ctx context.Context) (flood.Settings, flood.State, error) {
				s, err := netdsvc.Read(ctx, dial, clk)
				if err != nil || s.Firewall == nil || s.Firewall.Flood == nil {
					return flood.Settings{}, flood.State{}, errNoFlood
				}
				f := s.Firewall.Flood
				c := f.Config
				return flood.Settings{Protect: c.Router, HostFilter: c.HostFilter, SynPerSource: c.SynPerSource, SynTotal: c.SynTotal,
						EchoRate: c.EchoRate, ConnsPerSource: c.ConnsPerSource},
					flood.State{Router: s.Firewall.Router != nil, State: f.State, Mode: f.Mode, Counters: f.Counters, Dropped: f.Dropped,
						PerMin: f.PerMin, Alert: f.Alert, Alerts: f.Alerts}, nil
			},
			Send: func(ctx context.Context, st flood.Settings) (bool, string, error) {
				r, err := netdsvc.CallFlood(ctx, dial, clk, netdsvc.FloodRequest{Protect: st.Protect, HostFilter: st.HostFilter,
					SynPerSource: st.SynPerSource, SynTotal: st.SynTotal, EchoRate: st.EchoRate, ConnsPerSource: st.ConnsPerSource})
				return r.Applied, r.Code, err
			},
			Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// errNoFlood: nmb-netd answered without a flood status (an older netd, or no firewall).
const errNoFlood = backupError("fulld: nmb-netd has no flood status")
