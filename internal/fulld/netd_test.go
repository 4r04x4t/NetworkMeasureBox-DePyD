//go:build !router

package fulld

import (
	"context"
	"errors"
	"net"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/netd/firewall"
)

// Without nmb-netd the record says so and nothing else (nmbd holds no capability of its own).
func TestNetdMembersUnreachable(t *testing.T) {
	dial := func(context.Context) (net.Conn, error) { return nil, errors.New("no socket") }
	m := netdMembers(context.Background(), dial, clock.New(nil, nil))
	if len(m) != 1 || m[0].Name != "netd_state" || m[0].Value != "unreachable" {
		t.Fatalf("members %+v", m)
	}
}

// The firewall keeps the owner's web port open: it must be the daemon's.
func TestFirewallWebPortIsTheDaemons(t *testing.T) {
	if firewall.PortWeb != WebPort {
		t.Fatalf("firewall.PortWeb %d, WebPort %d", firewall.PortWeb, WebPort)
	}
}
