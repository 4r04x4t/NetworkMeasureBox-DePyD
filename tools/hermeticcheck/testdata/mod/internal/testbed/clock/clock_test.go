package clock

import (
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestAllowedRealClock(t *testing.T) {
	_ = time.Now()
	_ = time.Since(time.Time{})
	_ = "/proc/uptime" // want:abspath
}

// The clock's tests may read the real clock for one elapsed-time bound, nothing else.
func TestOtherRealClockCall(t *testing.T) {
	time.Sleep(time.Millisecond) // want:realclock
}
