//go:build !router

package fulld

import (
	"nmb/internal/netdsvc"
	"nmb/internal/status"
	"nmb/netd/uplink"
)

// failoverMembers are the WAN failover's members for the bot's alert (package G5b): the state,
// the primary WAN and the link that carries the traffic; none while failover is not checked.
func failoverMembers(u *netdsvc.UplinkView) []status.Member {
	if u == nil || u.Failover == nil {
		return nil
	}
	var primary, backup string
	for _, l := range u.Links {
		switch l.Role {
		case uplink.RolePrimary:
			primary = l.Name
		case uplink.RoleBackup:
			backup = l.Name
		}
	}
	active := primary
	if u.Failover.State == uplink.FailoverActive {
		active = backup
	}
	return []status.Member{{Name: "netd_failover_state", Value: sanitize(u.Failover.State)},
		{Name: "netd_failover_primary", Value: sanitize(primary)}, {Name: "netd_failover_active", Value: sanitize(active)}}
}
