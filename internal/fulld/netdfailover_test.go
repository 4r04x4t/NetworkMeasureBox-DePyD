//go:build !router

package fulld

import (
	"testing"

	"nmb/internal/netdsvc"
	"nmb/netd/uplink"
)

// G5b: the record names the link in use while the backup carries the traffic; no members
// without a failover check.
func TestFailoverMembers(t *testing.T) {
	if m := failoverMembers(&netdsvc.UplinkView{}); m != nil {
		t.Fatalf("without failover: %v", m)
	}
	u := &netdsvc.UplinkView{Links: []uplink.Uplink{{Name: "eth1", Role: uplink.RolePrimary}, {Name: "eth2", Role: uplink.RoleBackup}},
		Failover: &netdsvc.FailoverView{State: uplink.FailoverActive}}
	m := failoverMembers(u)
	if len(m) != 3 || m[0].Value != "on_backup" || m[1].Value != "eth1" || m[2].Value != "eth2" {
		t.Fatalf("members %v", m)
	}
}
