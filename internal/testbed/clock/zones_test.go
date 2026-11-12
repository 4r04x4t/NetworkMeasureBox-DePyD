package clock

import (
	"testing"
	"time"
)

// F-04f 6.4: every fixture zone loads from the embedded files; a DST zone has a gap and an
// overlap found by scanning, a zone without DST has neither.
func TestDSTGapAndOverlapFound(t *testing.T) {
	dst := map[string]bool{"Pacific/Chatham": true, "America/St_Johns": true,
		"Australia/Lord_Howe": true, "Europe/Berlin": true}
	for _, name := range FixtureZones() {
		loc, err := LoadZone(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		gap, okGap := DSTGap(loc, 2026)
		ov, okOv := DSTOverlap(loc, 2026)
		if okGap != dst[name] || okOv != dst[name] {
			t.Errorf("%s: gap %v overlap %v, want %v", name, okGap, okOv, dst[name])
			continue
		}
		if !dst[name] {
			continue
		}
		checkGap(t, name, loc, gap)
		checkOverlap(t, name, loc, ov)
	}
}

// checkGap: a local clock reading inside the gap does not exist in the zone.
func checkGap(t *testing.T, name string, loc *time.Location, gap Transition) {
	t.Helper()
	if gap.Gap() <= 0 {
		t.Errorf("%s: gap %v", name, gap.Gap())
		return
	}
	old := gap.At.In(time.FixedZone("before", gap.Before)).Add(gap.Gap() / 2)
	got := time.Date(old.Year(), old.Month(), old.Day(), old.Hour(), old.Minute(), 0, 0, loc)
	if got.Format("15:04") == old.Format("15:04") {
		t.Errorf("%s: the local time %s inside the gap exists", name, old.Format("15:04"))
	}
}

// checkOverlap: the local wall times just before and just after the transition read the same.
func checkOverlap(t *testing.T, name string, loc *time.Location, ov Transition) {
	t.Helper()
	if ov.Gap() >= 0 {
		t.Errorf("%s: overlap %v", name, ov.Gap())
	}
	first := ov.At.Add(ov.Gap()).In(loc)
	second := ov.At.In(loc)
	if first.Format("15:04") != second.Format("15:04") || first.Equal(second) {
		t.Errorf("%s: %v and %v are not one repeated local time", name, first, second)
	}
}

func TestOnlyFixtureZonesLoad(t *testing.T) {
	if _, err := LoadZone("Antarctica/Troll"); err == nil { // a real zone with no tie to any site (QB 8, 9)
		t.Fatal("a zone outside the fixtures loaded")
	}
	if _, err := LoadZone("../../etc/passwd"); err == nil {
		t.Fatal("a path loaded as a zone")
	}
}

// F-04d 4.9.1, F-04f 4.5.4: ZoneDatabase answers what the test set; the zones the test loads
// from the fixtures do not depend on it.
func TestZoneDatabaseFixtures(t *testing.T) {
	deb := ZoneDB{Present: true, Path: "/usr/share/zoneinfo", Version: "2026c", Kind: "tzif"}
	c := New(start(), nil, WithZoneDB(deb))
	if got := c.ZoneDatabase(); got != deb || c.ZoneInfo().Database != deb {
		t.Fatalf("profile default %+v", got)
	}
	c.NoZoneDatabase()
	if got := c.ZoneDatabase(); got.Present || got.Path != "" || got.Version != "" {
		t.Fatalf("after NoZoneDatabase %+v", got)
	}
	if _, err := LoadZone("Pacific/Chatham"); err != nil {
		t.Fatalf("a fixture zone needs the told database: %v", err)
	}
	c.WithZoneDatabase("/usr/share/zoneinfo", "2026c")
	if got := c.ZoneDatabase(); got != deb {
		t.Fatalf("WithZoneDatabase %+v", got)
	}
	if New(start(), nil).ZoneDatabase().Present {
		t.Fatal("a clock without a profile claims a zone database")
	}
}

// Catalogue row 1: a record and its read fall into the same 10-minute wall bucket unless the test
// steps across the boundary on purpose; the sample takes its time from the clock.
func TestCatalogue01WallBucketBoundary(t *testing.T) {
	bucket := func(c *FakeClock) int64 { return c.Wall().Unix() / 600 }
	c := New(time.Date(2026, time.November, 12, 9, 59, 0, 0, time.UTC), nil)
	written := bucket(c)
	c.Advance(10 * time.Second)
	if bucket(c) != written {
		t.Fatal("the fixed instant moved into another bucket by itself")
	}
	c.Advance(50 * time.Second)
	if bucket(c) != written+1 {
		t.Fatal("stepping across 10:00 on purpose did not change the bucket")
	}
}

// Catalogue row 7: a probe timer started 30 s after boot fires 60 s later; nothing compares a
// boot-relative reading with 0.
func TestCatalogue07ProbeTimerAfterBoot(t *testing.T) {
	c := New(start(), nil, WithUptime(30*time.Second))
	probe := c.NewTimer(time.Minute)
	c.Advance(59 * time.Second)
	if _, ok := received(probe.C()); ok {
		t.Fatal("fired early")
	}
	c.Advance(time.Second)
	if _, ok := received(probe.C()); !ok {
		t.Fatal("the probe did not fire 60 s after it started in the first minute after boot")
	}
	if b, _ := c.Boot(); b.Ms != 90_000 {
		t.Fatalf("boot ms %d", b.Ms)
	}
}
