package tier

import (
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// The tier's tests may sleep inside the one hung-test case; any other real-clock call is refused.
func TestHungSample(t *testing.T) {
	time.Sleep(time.Millisecond)
	_ = time.Now() // want:realclock
}
