package guestpkg

import (
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestBootSample(t *testing.T) {
	tier.Need(t, tier.Guest("debian-amd64"), tier.Feature("kvm"))
}

func TestUnitSample(t *testing.T) {}
