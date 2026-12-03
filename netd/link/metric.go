package link

import "nmb/platform/linux/rtnl"

// Default-route roles and their metrics (brief N-01 3.4, RoutePolicy).
const (
	RoleWired       = "wired_uplink"
	RoleWiFi        = "wifi_uplink"
	RoleUSBFallback = "usb_fallback"
	RoleUSBRescue   = "usb_rescue"
	RoleRouterWAN   = "router_wan"
	RoleWAN2Backup  = "wan2_backup"
	RoleFailover    = "wan2_active"
)

// Metric is the default-route metric of a role; ok is false for an unknown role.
func Metric(role string) (uint32, bool) {
	m, ok := map[string]uint32{
		RoleWired: 50, RoleWiFi: 600, RoleUSBFallback: 900, RoleUSBRescue: 40,
		RoleRouterWAN: 0, RoleWAN2Backup: 200, RoleFailover: 10,
	}[role]
	return m, ok
}

// Want is one default route the policy wants: one NMB route per link and family (NF-N01-5).
type Want struct {
	Link    int32
	Gateway string // literal; kept as given by the installer
	Role    string
}

// MetricPlan says which NMB default routes in the main table must go so that only the wanted
// metric stays on each link: every own default route on a wanted link whose metric differs.
// Foreign routes are never in the plan (N01-R04). In router mode the WAN routes are N-03's and
// the caller does not call it (brief 3.4).
func MetricPlan(s *rtnl.Snapshot, want []Want) (remove []rtnl.Route) {
	metrics := map[int32]uint32{}
	for _, w := range want {
		if m, ok := Metric(w.Role); ok {
			metrics[w.Link] = m
		}
	}
	for _, r := range s.Routes {
		m, ok := metrics[r.Link]
		if ok && r.Table == rtnl.TableMain && r.Default() && r.Owned() && r.Metric != m {
			remove = append(remove, r)
		}
	}
	return remove
}
