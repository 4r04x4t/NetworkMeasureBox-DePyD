//go:build !router

package netdsvc

import (
	"net/netip"

	"nmb/internal/config/speedconf"
	"nmb/internal/netd/ipv6lan"
	"nmb/internal/netd/lag"
	netdwan "nmb/internal/netd/wan"
)

// ReadLAGPlan reads [network] lag_* keys from root's nmb.conf and returns the validated Plan.
func ReadLAGPlan(root speedconf.Source) (lag.Plan, error) {
	vals, err := rootValues(root, []string{
		"lag_mode", "lag_name", "lag_interfaces", "lag_miimon_ms", "lag_lacp_rate",
	})
	if err != nil {
		return lag.Plan{}, err
	}
	return lag.Parse(vals)
}

// ReadBackupWANPlan reads [network] wan2_* keys from root's nmb.conf and returns the validated BackupPlan.
func ReadBackupWANPlan(root speedconf.Source) (netdwan.BackupPlan, error) {
	vals, err := rootValues(root, []string{
		"wan2_interface", "wan2_proto", "wan2_ip", "wan2_prefix", "wan2_gateway",
		"wan2_pppoe_user", "wan2_pppoe_password", "wan2_pppoe_service_name",
	})
	if err != nil {
		return netdwan.BackupPlan{}, err
	}
	return netdwan.ParseBackup(vals)
}

// PlanLANIPv6 delegates a /64 LAN subnet and ::1 router address from a DHCPv6-PD lease.
func PlanLANIPv6(lease ipv6lan.PrefixLease, subnetIndex uint16) (lan netip.Prefix, gw netip.Addr, err error) {
	return ipv6lan.DelegateLANPrefix(lease.Prefix, subnetIndex)
}
