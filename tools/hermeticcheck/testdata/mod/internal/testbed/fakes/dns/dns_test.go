package dns

import (
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestDNSClock(t *testing.T) {
	_ = time.Now() // want:realclock
}
