//go:build !router

package fulld

import (
	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/routerd"
	"nmb/internal/web/api/datacap"
	"nmb/internal/web/server"
)

// dataCapArea registers GET /api/data-cap over the daemon's speed store and live config.
func (p Places) dataCapArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		if gp.Store == nil {
			return nil
		}
		a, err := datacap.New(datacap.Deps{
			Usage: gp.Store.UsageView,
			Config: func() (speedconf.DataCap, float64) {
				var s speedconf.Settings
				if gp.Settings != nil {
					s = gp.Settings()
				} else {
					s = p.webSettings().Read()
				}
				return s.DataCap, s.Speedtest.DailyDataLimitMB
			},
			Clock: clk,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
