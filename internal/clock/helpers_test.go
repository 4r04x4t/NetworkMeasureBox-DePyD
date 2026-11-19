package clock

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Shared helpers of C-05a's clock tests (internal and external test files of package clock).

// testBootID is a boot id in the kernel's form (a UUID); only its first 8 digits are kept.
const testBootID = "0123abcd-0000-4000-8000-000000000001"

// monoBoot is a BootSource whose boottime runs on a second real clock's Mono, so the tests read
// time only through clocks under test (the realclock rule is not relaxed for these files).
type monoBoot struct {
	c      Clock
	base   Mono
	offset time.Duration
	id     string
}

func newMonoBoot(offset time.Duration) *monoBoot {
	c := New(nil, nil)
	return &monoBoot{c: c, base: c.Mono(), offset: offset, id: testBootID}
}

func (b *monoBoot) Boottime() (time.Duration, bool) { return b.offset + b.c.Mono().Sub(b.base), true }
func (b *monoBoot) BootID() (string, bool)          { return b.id, b.id != "" }

// zones is a ZoneSource with fixed answers that a test may change between calls.
type zones struct {
	db   ZoneDB
	name string
	ok   bool
}

func (z *zones) ZoneDatabase() ZoneDB { return z.db }
func (z *zones) Zone() (string, bool) { return z.name, z.ok }
func presentDB(path string) ZoneDB {
	return ZoneDB{Present: true, Path: path, Version: "2026c", Kind: "tzif"}
}
func fixtureFile(name string) string { return filepath.Join("testdata", "zoneinfo", name) }
func mustRead(t testing.TB, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p) // #nosec G304 -- a fixture of testdata
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// zoneTree lays the fixture zones out as a zone database folder under a fresh temporary folder:
// Europe/Berlin, Asia/Kathmandu, UTC and the in-folder link Etc/UTC -> ../UTC.
func zoneTree(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "zoneinfo")
	files := map[string]string{"Europe/Berlin": "Europe_Berlin", "Asia/Kathmandu": "Asia_Kathmandu", "UTC": "UTC"}
	for name, src := range files {
		writeFile(t, filepath.Join(dir, name), mustRead(t, fixtureFile(src)))
	}
	if err := os.MkdirAll(filepath.Join(dir, "Etc"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../UTC", filepath.Join(dir, "Etc", "UTC")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t testing.TB, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
