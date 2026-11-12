package addr // want:netnsmain

import (
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// A netns package with no TestMain at all: not host.Main(m) either.
func TestAddrAdd(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}
