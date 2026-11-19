package clock

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"
)

// Problem codes of the zone loader (brief C-05 3.3 step 5). They stay inside the package: the
// pinned Location() returns only (*time.Location, bool).
const (
	zoneOK             = ""
	zoneNameInvalid    = "zone_name_invalid"
	zoneNotFound       = "zone_not_found"
	zoneOutside        = "zone_outside_database"
	zoneFileInvalid    = "zone_file_invalid"
	zoneDatabaseAbsent = "zone_database_absent"
)

const (
	zoneKindTZif = "tzif"
	zoneNameMax  = 64       // F-04a 3.5.1 time_zone: 1-64 bytes
	zoneFileMax  = 64 << 10 // a TZif file of the zone database is far smaller (3,872 bytes in 2026e)
	tzifMagic    = "TZif"   // RFC 8536 3.1
	escapeProbe  = ".."     // a name os.Root always refuses as an escape
)

// zoneLoader loads zones confined to the reported zone database folder (O-F04-437). openRoot is
// os.OpenRoot; tests count its calls.
type zoneLoader struct {
	openRoot func(dir string) (*os.Root, error)
}

// validZoneName is the F-04a 3.5.1 time_zone grammar ([A-Za-z0-9_+/-], 1-64 bytes), narrowed to a
// relative path of non-empty segments none of which starts with '-'.
func validZoneName(name string) bool {
	if name == "" || len(name) > zoneNameMax {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !zoneNameByte(name[i]) {
			return false
		}
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg[0] == '-' {
			return false
		}
	}
	return true
}

// zoneNameByte reports whether b is allowed in a time_zone name.
func zoneNameByte(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	}
	return b == '_' || b == '+' || b == '/' || b == '-'
}

// loadZone loads the zone name from the database db, or gives a problem code and no location.
func (l zoneLoader) loadZone(db ZoneDB, name string) (*time.Location, string) {
	if !db.Present || db.Path == "" || db.Kind != zoneKindTZif {
		return nil, zoneDatabaseAbsent
	}
	if !validZoneName(name) {
		return nil, zoneNameInvalid
	}
	root, err := l.openRoot(db.Path)
	if err != nil {
		return nil, zoneDatabaseAbsent
	}
	defer func() { _ = root.Close() }()
	data, code := readZoneFile(root, name)
	if code != zoneOK {
		return nil, code
	}
	loc, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		return nil, zoneFileInvalid
	}
	return loc, zoneOK
}

// readZoneFile reads a regular TZif file of at most zoneFileMax bytes through the root, in the
// order of brief 3.3 step 4, so that a FIFO or a device can never block.
func readZoneFile(root *os.Root, name string) ([]byte, string) {
	fi, err := root.Stat(name)
	if err != nil {
		return nil, statProblem(root, err)
	}
	if !smallRegular(fi) {
		return nil, zoneFileInvalid
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, statProblem(root, err)
	}
	defer func() { _ = f.Close() }()
	return readOpenZone(f)
}

// readOpenZone is the part of brief 3.3 step 4 after the open: the type and size again on the
// open file (it may have changed since the Stat by name), then the capped read.
func readOpenZone(f *os.File) ([]byte, string) {
	if fi, err := f.Stat(); err != nil || !smallRegular(fi) {
		return nil, zoneFileInvalid
	}
	return readCapped(f)
}

// readCapped reads at most zoneFileMax bytes and refuses more (a file that grows during the
// read) and anything without the TZif magic.
func readCapped(r io.Reader) ([]byte, string) {
	data, err := io.ReadAll(io.LimitReader(r, zoneFileMax+1))
	if err != nil || len(data) > zoneFileMax || !strings.HasPrefix(string(data), tzifMagic) {
		return nil, zoneFileInvalid
	}
	return data, zoneOK
}

func smallRegular(fi fs.FileInfo) bool { return fi.Mode().IsRegular() && fi.Size() <= zoneFileMax }

// statProblem maps an error of the root to a code. os.Root's escape error is not exported, so it
// is taken from a probe that the root always refuses as an escape.
func statProblem(root *os.Root, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return zoneNotFound
	}
	if _, perr := root.Stat(escapeProbe); perr != nil && errors.Is(err, errors.Unwrap(perr)) {
		return zoneOutside
	}
	return zoneFileInvalid
}

// zoneKey is what a cached location was loaded for: the database (path and version, and also
// its presence and kind) and the zone name.
type zoneKey struct {
	db   ZoneDB
	name string
}

// zoneCache holds the one loaded location by its key.
type zoneCache struct {
	valid bool
	key   zoneKey
	loc   *time.Location
}

func (c *realClock) ZoneInfo() ZoneFacts {
	if c.zones == nil {
		return ZoneFacts{}
	}
	name, ok := c.zones.Zone()
	return ZoneFacts{Database: c.zones.ZoneDatabase(), Zone: name, ZoneKnown: ok}
}

// Location gives the display zone, or UTC and false when none is usable (F-04d 4.9.5).
func (c *realClock) Location() (*time.Location, bool) {
	zi := c.ZoneInfo()
	if !zi.ZoneKnown {
		return time.UTC, false
	}
	key := zoneKey{db: zi.Database, name: zi.Zone}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cache.valid || c.cache.key != key {
		loc, _ := c.loader.loadZone(zi.Database, zi.Zone)
		c.cache = zoneCache{valid: true, key: key, loc: loc}
	}
	if c.cache.loc == nil {
		return time.UTC, false
	}
	return c.cache.loc, true
}
