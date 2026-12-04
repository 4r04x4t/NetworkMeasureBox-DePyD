// Package uplink is netd's view of the box's uplinks (package G5, Python parity with
// nmb/netd/modes.py check_wan_failover and [network] wan_interface, wan2_interface, wan_mode):
// every link that can carry the box to the Internet, with its role, its priority, its state and
// its default-route metric. It reads only the rtnl snapshot and the checked settings; nothing
// here writes. Python's /api/system/interface_roles set the same keys.
package uplink
