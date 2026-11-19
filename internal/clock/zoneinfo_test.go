package clock_test

import (
	"testing"
	"time"

	"nmb/internal/clock"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/fakesys"
)

// T-C05-24, real clock: ZoneInfo is the source's facts as read; Location is UTC and false until
// the source names a zone, then that zone.
func TestZoneInfoRealClock(t *testing.T) {
	if zi := clock.New(nil, nil).ZoneInfo(); zi != (clock.ZoneFacts{}) {
		t.Fatalf("a nil ZoneSource gave %+v", zi)
	}
	db := clock.PresentDB(clock.ZoneTree(t))
	db.Version = "" // a source that gives no version
	z := clock.NewZones(db, "", false)
	c := clock.New(nil, z)
	if zi := c.ZoneInfo(); zi != (clock.ZoneFacts{Database: db}) {
		t.Fatalf("ZoneInfo %+v", zi)
	}
	if loc, ok := c.Location(); ok || loc != time.UTC {
		t.Fatalf("without a zone Location() %v %v", loc, ok)
	}
	*z = *clock.NewZones(db, "Asia/Kathmandu", true)
	if zi := c.ZoneInfo(); zi.Zone != "Asia/Kathmandu" || !zi.ZoneKnown {
		t.Fatalf("ZoneInfo %+v", zi)
	}
	if loc, ok := c.Location(); !ok || loc.String() != "Asia/Kathmandu" {
		t.Fatalf("Location() %v %v", loc, ok)
	}
}

// T-C05-24, FakeClock with the fakesys profiles: Debian (tzif) answers its zone, OpenWrt
// (posix_tz, no database) answers UTC and false, and ZoneInfo reports the profile's database.
func TestZoneInfoFakeProfiles(t *testing.T) {
	at := time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC)
	berlin, err := fake.LoadZone("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for name, wantOK := range map[string]bool{"debian-13": true, "openwrt-25.12-x86-64": false} {
		p, err := fakesys.ByName(name)
		if err != nil {
			t.Fatalf("profile %s: %v", name, err)
		}
		c, err := p.Clock(at, berlin)
		if err != nil {
			t.Fatal(err)
		}
		zi := c.ZoneInfo()
		if zi.Database != p.ZoneDB || zi.Zone != "Europe/Berlin" || !zi.ZoneKnown {
			t.Fatalf("%s: ZoneInfo %+v", name, zi)
		}
		if loc, ok := c.Location(); ok != wantOK || (!ok && loc != time.UTC) {
			t.Fatalf("%s: Location() %v %v", name, loc, ok)
		}
	}
}
