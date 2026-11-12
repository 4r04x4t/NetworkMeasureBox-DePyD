// Package clock is the test bed's fake clock (brief F-06 5.1): the Clock of F-04d 4.9.5
// (nmb/internal/clock.Clock, asserted at compile time) and the clock facts of F-04d 4.9.1
// (Monotonic, Boottime, BootID, ClockSync, ClockSteps, ZoneDatabase), driven only by the test.
// It never sleeps and never reads the real clock; the one real-time wait is BlockUntilWaiters,
// bounded by its limit. Its Mono values come from one nmb/internal/clock.ManualSource (F-04d
// 4.9.5, "Manual source for fakes"), so its Mono origin is not its boottime origin.
package clock

import (
	"regexp"
	"time"

	nmbclock "nmb/internal/clock"
)

// The fake implements the contract's Clock (KF-0074: a changed interface breaks this build).
var _ nmbclock.Clock = (*FakeClock)(nil)

// ZoneDB is an alias of the contract's type (the same type, not a copy), kept so that the
// fakesys profiles written against this package compile unchanged.
type ZoneDB = nmbclock.ZoneDB

// SyncState is the answer of ClockSync (F-04d 4.9.1: {synced, max_error_us?, source?}). Its Go
// type belongs to nmb/platform's System (N-17, P-10), which does not exist yet; this is the
// shape the fake answers until then.
type SyncState struct {
	Synced        bool
	MaxErrorUs    int64
	MaxErrorKnown bool
	Source        string // "" when unknown
}

// Step is one wall-clock step of more than 1 s, as ClockSteps reports it (F-04d 4.9.1, the
// clock_step event of F-04c). Like SyncState, a System fact whose Go type comes with
// nmb/platform's System.
type Step struct {
	Delta time.Duration // wall minus boottime moved by this much
	Wall  time.Time     // the wall time after the step, UTC
	Boot  nmbclock.BootStamp
}

// stepThreshold is the size above which a wall step is reported (F-04d 4.9.1: jumps over 1 s).
const stepThreshold = time.Second

// tzVersionPattern is the tz_version type of F-04d 4.9.5: four digits and one or two lower-case
// letters, at most 8 bytes. Anything else leaves the version absent.
const tzVersionPattern = `^[0-9]{4}[a-z]{1,2}$`

func tzVersion(v string) string {
	if len(v) <= 8 && regexp.MustCompile(tzVersionPattern).MatchString(v) {
		return v
	}
	return ""
}

// FixtureZoneDB is the answer of a base whose IANA zone database has the fixture zones'
// release: tz 2026c, as Debian 13's tzdata 2026c-0+deb13u1 (I-06 section 10) at its path. A test
// that wants Location to answer a zone passes WithZoneDB(FixtureZoneDB()) or a profile's value;
// without a present database Location answers UTC and false, as the real clock does.
func FixtureZoneDB() ZoneDB {
	return ZoneDB{Present: true, Path: "/usr/share/zoneinfo", Version: "2026c", Kind: "tzif"}
}
