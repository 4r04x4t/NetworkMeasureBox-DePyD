//go:build !router

package fulld

import (
	"nmb/internal/netd/firewall"
	"nmb/internal/status"
)

// floodMembers are the record's flood members (SEC-FLOOD): the state, the drops in all and per
// minute, and the alert the bot reads (netd_flood_alert true while nmb-netd sees a possible
// flood; netd_flood_alerts counts how often it rose).
func floodMembers(f *firewall.FloodStatus) []status.Member {
	if f == nil {
		return nil
	}
	return []status.Member{{Name: "netd_flood_state", Value: sanitize(f.State)},
		{Name: "netd_flood_dropped", Value: int64(min(f.Dropped, maxFigure))},
		{Name: "netd_flood_per_min", Value: int64(min(f.PerMin, maxFigure))},
		{Name: "netd_flood_alert", Value: f.Alert},
		{Name: "netd_flood_alerts", Value: int64(min(f.Alerts, maxFigure))}}
}
