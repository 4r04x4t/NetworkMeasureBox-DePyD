//go:build !router

package netdsvc

import (
	"context"
	"net"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/netd/mode"
	"nmb/platform/linux/rtnl"
)

// NETGAPS 1: net.mac names the WAN link with its address now, its factory address and
// network.wan_mac; without a known WAN it is refused.
func TestNetMACView(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	if a := m.netCall(ctx, NetRequest{Op: OpNetMAC}, now); a.Code != CodeNoWAN || a.MAC != nil {
		t.Fatalf("no WAN: %+v", a)
	}
	snap := &rtnl.Snapshot{Links: map[int32]rtnl.Link{4: {Index: 4, Name: "eth9", ARPType: 1,
		MAC: net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}, PermMAC: net.HardwareAddr{0x00, 0x1b, 0x21, 0x0a, 0x0b, 0x0c}}}}
	m.ap.k = &fakeKernel{snap: snap}
	set := map[string]string{"wan_interface": "eth9", "wan_mac": "02:11:22:33:44:55"}
	if a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: set}, now); !a.Applied {
		t.Fatalf("set: %+v", a)
	}
	a := m.netCall(ctx, NetRequest{Op: OpNetMAC}, now)
	want := MACView{Link: "eth9", Current: "02:11:22:33:44:55", Factory: "00:1b:21:0a:0b:0c", Setting: "02:11:22:33:44:55"}
	if a.MAC == nil || *a.MAC != want {
		t.Fatalf("view: %+v", a.MAC)
	}
	// no IFLA_PERM_ADDRESS: the address netd kept before it changed the link's
	snap.Links[4] = rtnl.Link{Index: 4, Name: "eth9", MAC: net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}}
	m.ap.wanMAC = &macRecord{Link: "eth9", Own: "00:1b:21:0a:0b:0d"}
	if a := m.netCall(ctx, NetRequest{Op: OpNetMAC}, now); a.MAC == nil || a.MAC.Factory != "00:1b:21:0a:0b:0d" {
		t.Fatalf("kept own address: %+v", a.MAC)
	}
}

// NETGAPS 1: a group address or all zeros is refused for wan_mac and nothing is applied.
func TestNetMACRefusals(t *testing.T) {
	m, _ := netBed(t, "")
	ctx := context.Background()
	now := nmbclock.New(nil, nil).Mono()
	for _, bad := range []string{"01:00:5e:00:00:01", "00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "02:11:22:33:44", "zz:11:22:33:44:55"} {
		a := m.netCall(ctx, NetRequest{Op: OpNetSet, ChangeID: "c1", Values: map[string]string{"wan_mac": bad}}, now)
		if a.Applied || (a.Code != CodeBadValue && a.Code != mode.CodeInvalid) {
			t.Errorf("%s: %+v", bad, a)
		}
		if m.net.pending != nil {
			t.Fatalf("%s: a change waits", bad)
		}
	}
}
