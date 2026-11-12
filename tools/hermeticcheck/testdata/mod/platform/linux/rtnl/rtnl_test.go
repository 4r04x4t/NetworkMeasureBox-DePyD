package rtnl

import (
	"net"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// A netns package outside internal/ and cmd/ (F-04d 4.16's backends): TestMain runs in the
// host's network namespace in run N, so it must be host.Main(m) and nothing else.
func TestMain(m *testing.M) { // want:netnsmain
	_, _ = net.Interfaces()
	m.Run()
}

func TestLinkAdd(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}
