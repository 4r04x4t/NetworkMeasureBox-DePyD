package clock

import (
	"embed"
	"fmt"
	"strings"
	"time"
)

// zoneFiles are the TZif files of the fixture zones, taken from the zone data embedded in Go
// go1.27.4 (lib/time/zoneinfo.zip, tz release 2026c). They are loaded with
// time.LoadLocationFromTZData because time.LoadLocation prefers the host's own zone database
// over the embedded one: so test zones never depend on the machine (5.1.3).
//
//go:embed zoneinfo/*
var zoneFiles embed.FS

// FixtureTZRelease is the tz release of the fixture zone files.
const FixtureTZRelease = "2026c"

// FixtureZones lists the zones a test may load (5.1.3): UTC, Pacific/Chatham (+12:45/+13:45,
// the zone of the gate's run B), America/St_Johns (-3:30 with DST), Asia/Kathmandu (+5:45),
// Australia/Lord_Howe (30-minute DST) and Europe/Berlin (DST gap and overlap).
func FixtureZones() []string {
	return []string{"UTC", "Pacific/Chatham", "America/St_Johns", "Asia/Kathmandu",
		"Australia/Lord_Howe", "Europe/Berlin"}
}

// LoadZone loads a fixture zone. Any other name is an error: tests use the fixtures only.
func LoadZone(name string) (*time.Location, error) {
	known := false
	for _, z := range FixtureZones() {
		known = known || z == name
	}
	if !known {
		return nil, fmt.Errorf("clock: %q is not a fixture zone (%v)", name, FixtureZones())
	}
	data, err := zoneFiles.ReadFile("zoneinfo/" + strings.ReplaceAll(name, "/", "_"))
	if err != nil {
		return nil, fmt.Errorf("clock: fixture zone %s: %w", name, err)
	}
	return time.LoadLocationFromTZData(name, data)
}

// Transition is a change of a zone's UTC offset.
type Transition struct {
	At     time.Time // the instant, UTC
	Before int       // offset in seconds before
	After  int       // offset in seconds after
}

// Gap is how much local time is skipped (After > Before) or repeated (After < Before).
func (tr Transition) Gap() time.Duration {
	return time.Duration(tr.After-tr.Before) * time.Second
}

// DSTGap returns the first transition of the year in which the offset grows (local time skips),
// found by scanning the zone, never from a written-down date.
func DSTGap(loc *time.Location, year int) (Transition, bool) {
	return findTransition(loc, year, func(tr Transition) bool { return tr.After > tr.Before })
}

// DSTOverlap returns the first transition of the year in which the offset shrinks (local time
// repeats).
func DSTOverlap(loc *time.Location, year int) (Transition, bool) {
	return findTransition(loc, year, func(tr Transition) bool { return tr.After < tr.Before })
}

func findTransition(loc *time.Location, year int, want func(Transition) bool) (Transition, bool) {
	t := time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
	end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)
	for t.Before(end) {
		_, next := t.ZoneBounds()
		if next.IsZero() || !next.Before(end) {
			return Transition{}, false
		}
		_, before := t.Zone()
		_, after := next.Zone()
		tr := Transition{At: next.UTC(), Before: before, After: after}
		if before != after && want(tr) {
			return tr, true
		}
		t = next
	}
	return Transition{}, false
}
