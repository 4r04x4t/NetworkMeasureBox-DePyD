package link

import (
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// The negative case: a netns package outside internal/ and cmd/ whose TestMain is host.Main(tm).
func TestMain(tm *testing.M) { host.Main(tm) }

func TestLinkSet(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}
