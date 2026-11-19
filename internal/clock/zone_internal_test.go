package clock

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// countingLoader is the zone loader with a counter of root opens.
func countingLoader(n *int) zoneLoader {
	return zoneLoader{openRoot: func(dir string) (*os.Root, error) { *n++; return os.OpenRoot(dir) }}
}

// hostileTree is zoneTree plus the refused entries of T-C05-23.
func hostileTree(t *testing.T) string {
	t.Helper()
	dir := zoneTree(t)
	outside := filepath.Join(filepath.Dir(dir), "outside")
	writeFile(t, outside, mustRead(t, fixtureFile("UTC")))
	links := map[string]string{"Abs/Out": outside, "Rel/Out": "../../outside"}
	for name, target := range links {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "Not/TZif"), []byte("this is no zone file\n"))
	big := paddedZone(t, 70<<10) // a valid TZif file that LoadLocationFromTZData accepts
	writeFile(t, filepath.Join(dir, "Big/Zone"), big)
	if err := syscall.Mkfifo(filepath.Join(dir, "Fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// T-C05-23 (O-F04-437): valid names load from the folder, every refusal has its code.
func TestLoadZoneConfined(t *testing.T) {
	dir := hostileTree(t)
	t.Setenv("ZONEINFO", filepath.Join(t.TempDir(), "elsewhere")) // must be ignored
	var opens int
	l := countingLoader(&opens)
	at := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	for name, off := range map[string]int{"Europe/Berlin": 7200, "Asia/Kathmandu": 20700, "UTC": 0, "Etc/UTC": 0} {
		loc, code := l.loadZone(presentDB(dir), name)
		if code != zoneOK || loc == nil {
			t.Fatalf("%s: code %q", name, code)
		}
		if _, got := at.In(loc).Zone(); got != off || loc.String() != name {
			t.Fatalf("%s: offset %d name %s", name, got, loc)
		}
	}
	refused := map[string]string{
		"/Europe/Berlin": zoneNameInvalid, "Europe//Berlin": zoneNameInvalid, "Europe/Berlin/": zoneNameInvalid,
		"-x": zoneNameInvalid, "zone.tab": zoneNameInvalid, strings.Repeat("A", 65): zoneNameInvalid,
		"../outside": zoneNameInvalid, "": zoneNameInvalid,
		"Abs/Out": zoneOutside, "Rel/Out": zoneOutside, "Europe/Nowhere": zoneNotFound,
		"Not/TZif": zoneFileInvalid, "Fifo": zoneFileInvalid, "Big/Zone": zoneFileInvalid,
	}
	for name, want := range refused {
		if loc, code := l.loadZone(presentDB(dir), name); code != want || loc != nil {
			t.Errorf("%q: code %q, want %q", name, code, want)
		}
		c := New(nil, &zones{db: presentDB(dir), name: name, ok: true})
		if loc, ok := c.Location(); ok || loc != time.UTC {
			t.Errorf("%q: Location() %v %v", name, loc, ok)
		}
	}
}

// T-C05-23: an absent database, a posix_tz one and an empty path open nothing.
func TestLoadZoneAbsentOpensNothing(t *testing.T) {
	dir := zoneTree(t)
	var opens int
	l := countingLoader(&opens)
	for _, db := range []ZoneDB{
		{Present: false, Path: dir, Kind: "tzif"}, {Present: true, Path: dir, Kind: "posix_tz"},
		{Present: true, Kind: "tzif"}, {Present: true, Path: filepath.Join(dir, "missing"), Kind: "tzif"},
	} {
		if loc, code := l.loadZone(db, "UTC"); code != zoneDatabaseAbsent || loc != nil {
			t.Fatalf("%+v: code %q", db, code)
		}
	}
	if opens != 1 { // only the missing folder was tried
		t.Fatalf("%d root opens, want 1", opens)
	}
}

// T-C05-23: the location is cached by database and name; a change of either reloads.
func TestLocationCache(t *testing.T) {
	dir := zoneTree(t)
	var opens int
	z := &zones{db: presentDB(dir), name: "Europe/Berlin", ok: true}
	c := New(nil, z).(*realClock)
	c.loader = countingLoader(&opens)
	steps := []struct {
		change func()
		opens  int
		zone   string
	}{
		{func() {}, 1, "Europe/Berlin"},
		{func() {}, 1, "Europe/Berlin"},
		{func() { z.name = "Asia/Kathmandu" }, 2, "Asia/Kathmandu"},
		{func() { z.db.Version = "2026d" }, 3, "Asia/Kathmandu"},
		{func() {}, 3, "Asia/Kathmandu"},
	}
	for i, s := range steps {
		s.change()
		loc, ok := c.Location()
		if !ok || loc.String() != s.zone || opens != s.opens {
			t.Fatalf("step %d: %v %v, %d opens", i, loc, ok, opens)
		}
	}
}

// T-C05-05 (R11): names and file bytes from the fuzzer never panic and never load anything
// from outside the fixture root.
func FuzzLoadZone(f *testing.F) {
	f.Add("Europe/Berlin", []byte("TZif"))
	f.Add("../x", []byte{})
	f.Add("a/b", []byte("TZif2\x00\x00"))
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		dir := filepath.Join(t.TempDir(), "zi")
		writeFile(t, filepath.Join(dir, "Fuzz", "Zone"), data)
		l := zoneLoader{openRoot: os.OpenRoot}
		loc, code := l.loadZone(presentDB(dir), name)
		if (loc == nil) == (code == zoneOK) {
			t.Fatalf("%q: loc %v code %q", name, loc, code)
		}
		if loc != nil && name != "Fuzz/Zone" {
			t.Fatalf("%q loaded although only Fuzz/Zone exists", name)
		}
	})
}

// paddedZone is the Europe/Berlin fixture padded with zeros to size bytes. Go's TZif parser
// ignores bytes after the footer, so without the cap it loads (review round 1).
func paddedZone(t *testing.T, size int) []byte {
	t.Helper()
	data := mustRead(t, fixtureFile("Europe_Berlin"))
	data = append(data, make([]byte, size-len(data))...)
	if _, err := time.LoadLocationFromTZData("Europe/Berlin", data); err != nil {
		t.Fatalf("padded fixture does not load: %v", err)
	}
	return data
}

// T-C05-23 (brief 3.3 step 4, review round 1): a file of at most 64 KiB when stat'ed by name that
// grows past 64 KiB before the read is refused; one of exactly 64 KiB loads.
func TestZoneFileGrowsAfterStat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Grow")
	writeFile(t, path, paddedZone(t, zoneFileMax))
	f, err := os.Open(path) // #nosec G304 -- test file in t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, code := readOpenZone(f); code != zoneOK {
		t.Fatalf("64 KiB file: %q", code)
	}
	writeFile(t, path, paddedZone(t, zoneFileMax+1))
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if _, code := readOpenZone(f); code != zoneFileInvalid {
		t.Fatalf("grown file: %q", code)
	}
}

// T-C05-23 (brief 3.3 step 4, review round 1): the read cap holds even when the size checks
// were passed, as with a file that grows between the open file's Stat and the read.
func TestZoneReadCapped(t *testing.T) {
	if _, code := readCapped(bytes.NewReader(paddedZone(t, zoneFileMax))); code != zoneOK {
		t.Fatalf("64 KiB: %q", code)
	}
	if _, code := readCapped(bytes.NewReader(paddedZone(t, zoneFileMax+1))); code != zoneFileInvalid {
		t.Fatalf("64 KiB + 1: %q", code)
	}
}
