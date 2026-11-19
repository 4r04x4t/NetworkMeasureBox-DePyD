package clock

import (
	"testing"
	"time"
)

// Test-only exports for the external test files of package clock (not part of the API shape:
// conformance.APIShape reads non-test files only).

// MonoBoot is the test BootSource over a second real clock.
type MonoBoot = monoBoot

// Zones is the test ZoneSource.
type Zones = zones

// TestBootID is the boot id of NewMonoBoot.
const TestBootID = testBootID

// NewMonoBoot, PresentDB and ZoneTree export the helpers of helpers_test.go.
func NewMonoBoot(offset time.Duration) *MonoBoot { return newMonoBoot(offset) }
func PresentDB(path string) ZoneDB               { return presentDB(path) }
func ZoneTree(t testing.TB) string               { return zoneTree(t) }

// NewZones returns a test ZoneSource.
func NewZones(db ZoneDB, name string, ok bool) *Zones { return &zones{db: db, name: name, ok: ok} }

// IsBadMonoCause reports whether err is the clock's cause of an unhonourable deadline.
func IsBadMonoCause(err error) bool {
	_, ok := err.(badMono)
	return ok
}
