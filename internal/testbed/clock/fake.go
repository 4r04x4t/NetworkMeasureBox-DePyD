package clock

import (
	"fmt"
	"sync"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/reserved"
)

// DefaultUptime is the uptime a FakeClock starts with: not zero, so code that treats 0 as
// "never" or "just booted" is caught (5.1.2).
const DefaultUptime = 3*time.Hour + 7*time.Minute + 11*time.Second

// stepBuffer is how many unread wall steps ClockSteps keeps; older ones are dropped and counted.
const stepBuffer = 64

// FakeClock is a clock that moves only when the test moves it. All readings and timers are
// under one mutex; the elapsed count is an int64 under that mutex, safe on 32-bit CPUs.
type FakeClock struct {
	mu sync.Mutex

	src       *nmbclock.ManualSource // gives Mono: elapsed after its own origin
	elapsed   int64                  // ns since the fake was built: the source of in-process time
	bootBase  time.Duration          // boottime minus elapsed minus suspended
	monoBase  time.Duration          // CLOCK_MONOTONIC minus elapsed
	suspended time.Duration          // suspended time of this boot
	bootN     uint32
	bootKnown bool

	wall    time.Time
	loc     *time.Location
	locName string
	locSet  bool
	syncSt  SyncState
	zoneDB  ZoneDB

	timers  timerHeap
	seq     uint64
	waiters int
	changed chan struct{}

	steps        chan Step
	stepsDropped int
	badDeadlines int
}

// Option sets a FakeClock up.
type Option func(*FakeClock)

// WithUptime starts the clock at this uptime (catalogue row 7: "30 s after boot").
func WithUptime(d time.Duration) Option {
	return func(c *FakeClock) {
		c.bootBase, c.monoBase = d, d
	}
}

// WithBootUnknown makes Boot, Boottime and BootID answer "unknown".
func WithBootUnknown() Option { return func(c *FakeClock) { c.bootKnown = false } }

// WithZoneDB sets the answer of ZoneDatabase (a fakesys profile passes its base's value). A
// version that is not a tz_version is left absent.
func WithZoneDB(z ZoneDB) Option {
	return func(c *FakeClock) {
		z.Version = tzVersion(z.Version)
		c.zoneDB = z
	}
}

// New returns a clock whose wall time is start (kept in UTC) and whose display zone is loc
// (nil: no zone set). Boot id reserved.BootID(1), uptime DefaultUptime, no zone database (so
// Location answers UTC and false until WithZoneDB or WithZoneDatabase gives a present one, as the
// real clock does), and not synced (the fail-safe answer until the test says otherwise).
func New(start time.Time, loc *time.Location, opts ...Option) *FakeClock {
	c := &FakeClock{
		src:      nmbclock.NewManualSource(),
		bootBase: DefaultUptime, monoBase: DefaultUptime, bootN: 1, bootKnown: true,
		wall:    start.UTC(),
		changed: make(chan struct{}), steps: make(chan Step, stepBuffer),
	}
	if loc != nil {
		c.loc, c.locName, c.locSet = loc, loc.String(), true
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Mono is the in-process instant: the elapsed count after this clock's own origin (F-04d 4.9.5).
// Its origin is not boottime's: a Mono cannot be turned into a boot-relative value.
func (c *FakeClock) Mono() nmbclock.Mono {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.monoLocked()
}

func (c *FakeClock) monoLocked() nmbclock.Mono { return c.src.Mono(time.Duration(c.elapsed)) }

// Wall is the wall clock in UTC.
func (c *FakeClock) Wall() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

// Location is the display zone, or UTC and false when no zone is set or the zone database is
// absent (F-04d 4.9.5, the Location row).
func (c *FakeClock) Location() (*time.Location, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.locSet || !c.zoneDB.Present {
		return time.UTC, false
	}
	return c.loc, true
}

// ZoneInfo is the zone database and the current zone name.
func (c *FakeClock) ZoneInfo() nmbclock.ZoneFacts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nmbclock.ZoneFacts{Database: c.zoneDB, Zone: c.locName, ZoneKnown: c.locSet}
}

// ZoneDatabase is the zone database the box has.
func (c *FakeClock) ZoneDatabase() ZoneDB {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.zoneDB
}

// Monotonic is CLOCK_MONOTONIC: uptime plus elapsed, without suspended time.
func (c *FakeClock) Monotonic() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.monoBase + time.Duration(c.elapsed), true
}

// Boottime is CLOCK_BOOTTIME: uptime plus elapsed plus suspended time.
func (c *FakeClock) Boottime() (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.boottimeLocked(), c.bootKnown
}

func (c *FakeClock) boottimeLocked() time.Duration {
	return c.bootBase + time.Duration(c.elapsed) + c.suspended
}

// BootID is the full boot id (reserved.BootID of the boot number).
func (c *FakeClock) BootID() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.bootKnown {
		return "", false
	}
	return reserved.BootID(c.bootN), true
}

// Boot is the boot stamp: 8 hex digits of the boot id and Boottime in ms.
func (c *FakeClock) Boot() (nmbclock.BootStamp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bootLocked()
}

func (c *FakeClock) bootLocked() (nmbclock.BootStamp, bool) {
	if !c.bootKnown {
		return nmbclock.BootStamp{}, false
	}
	return nmbclock.BootStamp{Boot: fmt.Sprintf("%08x", c.bootN), Ms: c.boottimeLocked().Milliseconds()}, true
}

// ClockSync is the synchronisation state.
func (c *FakeClock) ClockSync() SyncState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.syncSt
}

// ClockSteps delivers wall steps of more than 1 s.
func (c *FakeClock) ClockSteps() <-chan Step { return c.steps }

// StepsDropped counts steps that did not fit into the unread buffer.
func (c *FakeClock) StepsDropped() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stepsDropped
}

// SetSync sets the synchronisation state; maxErrorUs < 0 means no error figure. The source is
// left as it was (SetSyncSource sets it).
func (c *FakeClock) SetSync(synced bool, maxErrorUs int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncSt = SyncState{Synced: synced, MaxErrorUs: max(maxErrorUs, 0), MaxErrorKnown: maxErrorUs >= 0,
		Source: c.syncSt.Source}
}

// SetSyncSource sets the time source ClockSync names (F-04d 4.9.1 source?); "" means unknown.
func (c *FakeClock) SetSyncSource(source string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncSt.Source = source
}

// SetLocation changes the display zone without moving the instant (first-start setup, a move).
func (c *FakeClock) SetLocation(loc *time.Location) {
	if loc == nil {
		c.NoLocation()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loc, c.locName, c.locSet = loc, loc.String(), true
}

// NoLocation removes the display zone: Location answers UTC and false.
func (c *FakeClock) NoLocation() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loc, c.locName, c.locSet = nil, "", false
}

// WithZoneDatabase makes ZoneDatabase answer a present database of kind tzif. A version that is
// not a tz_version (F-04d 4.9.5: "2026c") is left absent, never kept as given.
func (c *FakeClock) WithZoneDatabase(path, version string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zoneDB = ZoneDB{Present: true, Path: path, Version: tzVersion(version), Kind: "tzif"}
}

// NoZoneDatabase makes ZoneDatabase answer "absent". The zones a test loads from the fixtures
// are not affected: only what the product is told changes.
func (c *FakeClock) NoZoneDatabase() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zoneDB = ZoneDB{}
}
