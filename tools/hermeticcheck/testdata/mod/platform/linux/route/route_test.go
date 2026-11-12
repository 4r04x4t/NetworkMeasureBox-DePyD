package route

import (
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// host.Main with an argument that is not TestMain's own m: wrap runs in the host's namespace.
func TestMain(m *testing.M) { host.Main(wrap(m)) } // want:netnsmain

func wrap(m *testing.M) *testing.M { return m }

func TestRouteAdd(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}
