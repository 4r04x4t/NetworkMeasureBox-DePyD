package netnspkg

import (
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { // want:netnsmain
	setup()
	host.Main(m)
}

func setup() {}

func TestGood(t *testing.T) {
	tier.Need(t, tier.Netns)
	netns.Run(t, func(tb *netns.Bed) {})
}

func TestBad(t *testing.T) { // want:netnsshape
	tier.Need(t, tier.Netns, tier.Feature("users"))
	x := 1
	netns.Run(t, func(tb *netns.Bed) { _ = x })
}
