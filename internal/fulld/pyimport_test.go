//go:build !router

package fulld

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store/sqlite"
	fakeclock "nmb/internal/testbed/clock"
)

// pyFixture writes a made-up database in the Python NMB layout (no real data).
func pyFixture(t *testing.T, base time.Time) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "python.db")
	c, err := sq.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ms := func(d time.Duration) int64 { return base.Add(d).UnixMilli() }
	stmts := []string{
		"CREATE TABLE target(id INTEGER PRIMARY KEY, addr TEXT, label TEXT, enabled INTEGER, role TEXT)",
		"CREATE TABLE ping_minute(ts INTEGER, target_id INTEGER, sent INTEGER, lost INTEGER, rtt_min INTEGER, rtt_avg INTEGER, rtt_max INTEGER, rtt_p95 INTEGER, jitter_us INTEGER)",
		"CREATE TABLE outage(id INTEGER PRIMARY KEY, start_ts INTEGER, end_ts INTEGER, cause TEXT, box_mode TEXT, uplink_kind TEXT, isp_path TEXT, setup_source TEXT)",
		"CREATE TABLE speedtest(id INTEGER PRIMARY KEY, ts INTEGER, trigger TEXT, status TEXT, server_id INTEGER, server_name TEXT, down_bps INTEGER, up_bps INTEGER, ping_us INTEGER, jitter_us INTEGER, loss_pct REAL, result_url TEXT, raw_json TEXT, error TEXT, engine TEXT, connection_type TEXT)",
		"INSERT INTO target VALUES(1, '192.0.2.10', 'Test A', 1, 'Public DNS'), (2, '198.51.100.7', 'Test B', 1, 'Local Gateway')",
		"INSERT INTO ping_minute VALUES" +
			"(" + itoa(ms(-2*time.Hour)) + ", 1, 120, 0, 9000, 10000, 12000, 11000, 400)," +
			"(" + itoa(ms(-2*time.Hour)) + ", 2, 120, 3, 1000, 1500, 2000, 1800, NULL)," +
			"(" + itoa(ms(-time.Hour)) + ", 1, 120, 120, NULL, NULL, NULL, NULL, NULL)," +
			"(" + itoa(ms(-time.Hour)) + ", 9, 120, 0, 1, 1, 1, 1, 1)," + // unknown target
			"(" + itoa(ms(time.Hour)) + ", 1, 120, 0, 1, 1, 1, 1, 1)", // above the floor
		"INSERT INTO outage VALUES(1, " + itoa(ms(-time.Hour)) + ", " + itoa(ms(-time.Hour+time.Minute)) + ", 'all probe targets unreachable', NULL, NULL, NULL, NULL)," +
			"(2, " + itoa(ms(-30*time.Minute)) + ", NULL, 'all probe targets unreachable', NULL, NULL, NULL, NULL)",
		"INSERT INTO speedtest(id, ts, trigger, status, engine, down_bps, up_bps, ping_us, connection_type) VALUES" +
			"(1, " + itoa(ms(-90*time.Minute)) + ", 'schedule', 'ok', 'cloudflare', 300000000, 50000000, 9000, 'fiber')," +
			"(2, " + itoa(ms(-80*time.Minute)) + ", 'schedule', 'skipped_busy', 'all', NULL, NULL, NULL, NULL)," +
			"(3, " + itoa(ms(-70*time.Minute)) + ", 'telegram', 'error', 'iperf3', NULL, NULL, NULL, NULL)," +
			"(5, " + itoa(ms(-60*time.Minute)) + ", 'schedule', 'ok', 'iperf3', 1, 1, 1, NULL)," +
			"(4, " + itoa(ms(-90*time.Minute)) + ", 'schedule', 'ok', 'cloudflare', 310000000, 51000000, 9000, 'fiber')", // same cycle time
	}
	stmts = append(stmts, "UPDATE speedtest SET raw_json = '[1, 2]' WHERE id = 5")
	for _, s := range stmts {
		if err := c.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return path
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// newStoreAt opens an empty store on a fake clock at t0; it closes when the test ends.
func newStoreAt(t *testing.T, t0 time.Time) *sqlite.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: fakeclock.New(t0, nil)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// storeAndPython opens an empty store on a fake clock at t0 and the Python fixture database;
// both close when the test ends.
func storeAndPython(t *testing.T, t0 time.Time) (*sqlite.Store, *sqlite.PyReader) {
	t.Helper()
	st := newStoreAt(t, t0)
	py, err := sqlite.OpenPython(pyFixture(t, t0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = py.Close() })
	return st, py
}

func TestImportPythonDatabase(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	st, py := storeAndPython(t, t0)
	got, err := importPy(t.Context(), py, st, t0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Minutes != 3 || got.Outages != 1 || got.Speeds != 4 || got.Refused != 1 || got.Skipped != 2 {
		t.Fatalf("counts %+v", got)
	}
	if _, err := importPy(t.Context(), py, st, t0); !errors.Is(err, sqlite.ErrImported) {
		t.Fatalf("second import: %v", err)
	}
	// a batch written twice (an import that stopped and was run again) writes nothing new
	again, err := st.ImportPythonBatch(t.Context(), sqlite.PyBatch{Floor: t0.UnixMilli(), Targets: map[int64]int64{1: 5},
		Minutes: []sqlite.PyMinute{{Target: 1, TS: t0.Add(-2 * time.Hour).UnixMilli(), Sent: 120}}})
	if err != nil || again.Minutes != 0 || again.Skipped != 1 {
		t.Fatalf("rerun %+v %v", again, err)
	}
	checkImportedRows(t, st, t0)
}

// probe.outages on the database: the closed outages, imported ones too, numbered in time order.
func TestOutageRowsFromStore(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	st, py := storeAndPython(t, t0)
	if _, err := importPy(t.Context(), py, st, t0); err != nil {
		t.Fatal(err)
	}
	h := &History{db: st, clk: fakeclock.New(t0, nil)}
	rows, more, ok := h.OutageRows(0, 64)
	if !ok || more || len(rows) != 1 || rows[0].ID != 1 || rows[0].EndTS-rows[0].StartTS != 60_000 || rows[0].Cause != "all_targets_lost" {
		t.Fatalf("%+v %v %v", rows, more, ok)
	}
	if rows, more, ok := h.OutageRows(1, 64); !ok || more || len(rows) != 0 {
		t.Fatalf("after 1: %+v", rows)
	}
	if rows, more, _ := h.OutageRows(0, 0); len(rows) != 0 || !more {
		t.Fatalf("limit 0: %+v %v", rows, more)
	}
}

func TestImportPythonRefusals(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "notadb")
	if err := os.WriteFile(bad, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{bad, filepath.Join(t.TempDir(), "missing.db"), t.TempDir()} {
		if _, err := sqlite.OpenPython(p); err == nil {
			t.Errorf("%s opened", p)
		}
	}
	link := filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(pyFixture(t, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)), link); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlite.OpenPython(link); err == nil {
		t.Error("a link was followed")
	}
	var out, errOut bytes.Buffer
	d := PyImportDeps{UID: 1000, Places: Places{Known: true}, Daemon: func() (uint32, uint32, string) { return 1, 1, "" }}
	if code := ImportPython(d, bad, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "root only") {
		t.Fatalf("%d %q", code, errOut.String())
	}
}

// The root command stages the file as the daemon's (here: the test's own uid), refuses a second
// one, and the daemon imports it at its start and deletes it.
func TestImportPythonStagedAndImportedAtStart(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, historyFolder), 0o700); err != nil {
		t.Fatal(err)
	}
	me := func() (uint32, uint32, string) { return uint32(os.Getuid()), uint32(os.Getgid()), "" } // #nosec G115 -- small test values; a Linux uid fits uint32
	d := PyImportDeps{UID: rootUID, Places: Places{Known: true, StateRoot: state}, Daemon: me}
	src := pyFixture(t, t0)
	var out, errOut bytes.Buffer
	if code := ImportPython(d, src, &out, &errOut); code != 0 || !strings.Contains(out.String(), pyStageName) {
		t.Fatalf("%d %q %q", code, out.String(), errOut.String())
	}
	staged := filepath.Join(state, historyFolder, pyStageName)
	if fi, err := os.Lstat(staged); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("staged %v %v", fi, err)
	}
	errOut.Reset()
	if code := ImportPython(d, src, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "already waits") {
		t.Fatalf("second stage %d %q", code, errOut.String())
	}
	if code := ImportPython(d, filepath.Join(t.TempDir(), "x"), &out, &errOut); code != 1 {
		t.Fatal("a missing file was staged")
	}
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, err := NewHistory(t.Context(), st, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.db = st
	h.importStaged(filepath.Join(state, historyFolder))
	h.imports.Wait()
	if _, err := os.Lstat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file left: %v", err)
	}
	page, err := st.Speedtests(t.Context(), t0.Add(-3*time.Hour), t0, "", 10)
	if err != nil || len(page.Rows) != 4 {
		t.Fatalf("speed rows %d %v", len(page.Rows), err)
	}
	h.Close(time.Second)
}

// Imported Python rows carry up to 5 KB of raw_json each: a results page is cut to one IPC frame
// (the live --results got "internal" on the Pi before).
func TestResultsPageFitsAFrame(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	path := pyFixture(t, t0)
	addBigRows(t, path, t0)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	py, err := sqlite.OpenPython(path)
	if err != nil {
		t.Fatal(err)
	}
	defer py.Close()
	if _, err := importPy(t.Context(), py, st, t0); err != nil {
		t.Fatal(err)
	}
	seen := pageThrough(t, &History{db: st, clk: fakeclock.New(t0, nil)})
	if seen != 64 {
		t.Fatalf("saw %d rows, want 64", seen)
	}
}

// addBigRows adds 60 speed rows of about 5 KB raw_json each to the Python fixture at path.
func addBigRows(t *testing.T, path string, t0 time.Time) {
	t.Helper()
	c, err := sq.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	big := `{"x":"` + strings.Repeat("a", 4900) + `"}`
	for i := range 60 {
		if err := c.Exec("INSERT INTO speedtest(id, ts, trigger, status, engine, raw_json) VALUES(" + itoa(int64(100+i)) + ", " +
			itoa(t0.Add(-time.Duration(60-i)*time.Minute).UnixMilli()-7) + ", 'schedule', 'ok', 'fastcom', '" + big + "')"); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Close()
}

// pageThrough reads every results page from h, each within one IPC frame, and returns the rows seen.
func pageThrough(t *testing.T, h *History) int {
	t.Helper()
	seen, after := 0, int64(0)
	for range 100 {
		rows, more, ok := h.Rows(after, 50)
		size := 0
		for _, r := range rows {
			b, _ := json.Marshal(r)
			size += len(b)
		}
		if !ok || size > resultsPageBytes+6000 || len(rows) == 0 && more {
			t.Fatalf("page of %d rows, %d bytes, ok %v", len(rows), size, ok)
		}
		seen += len(rows)
		if !more {
			break
		}
		after = rows[len(rows)-1].ID
	}
	return seen
}

// checkImportedRows: the imported speed tests and the outage with its cause are in the store.
func checkImportedRows(t *testing.T, st *sqlite.Store, t0 time.Time) {
	t.Helper()
	page, err := st.Speedtests(t.Context(), t0.Add(-3*time.Hour), t0, "", 10)
	if err != nil || len(page.Rows) != 4 {
		t.Fatalf("speed rows %v %v", page, err)
	}
	outs, err := st.Outages(t.Context(), t0.Add(-3*time.Hour), t0, "", 10)
	if err != nil || len(outs.Rows) != 1 || func() bool { c, _ := outs.Rows[0].CauseCode.Get(); return c != "all_targets_lost" }() {
		t.Fatalf("outages %+v %v", outs, err)
	}
}
