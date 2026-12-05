package speedstore

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/statefile"
)

func fileSizes(t *testing.T, dir string) (n int, total int64, biggest int64) {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		n++
		total += fi.Size()
		biggest = max(biggest, fi.Size())
	}
	return n, total, biggest
}

// SPD1-R14 (round 2, F2): without the stick the rows are kept in memory, bounded by the bytes of
// their lines; the oldest go first, ids grow by one; nothing is written to any file; the status
// says the rows and counters are lost at a restart.
func TestMemoryRingBoundedByBytes(t *testing.T) {
	s := openStore(t, nil, fakeClock(at()))
	for i := 1; i <= 300; i++ {
		id, err := s.Append(okRow(int64(i)))
		if err != nil || id != int64(i) {
			t.Fatalf("append %d: id %d %v", i, id, err)
		}
	}
	if s.mem.bytes > memBytes || len(s.mem.rows) < 20 {
		t.Fatalf("memory holds %d rows, %d bytes", len(s.mem.rows), s.mem.bytes)
	}
	wantConsecutive(t, allRows(t, s), 300)
	f := s.Facts()
	if f.ResultsStore != PlaceMemory || !f.ResultsLostAtRestart || !f.UsageResetAtBoot || f.UsageStore != PlaceMemory {
		t.Fatalf("facts %+v", f)
	}
	if err := s.AddUsage("eth0.2", 10); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Rows(0, 1); p.Usage.DayBytes != 10 {
		t.Fatalf("usage %+v", p.Usage)
	}
}

// SPD1-R14: on the stick a torn or foreign line is skipped and counted, the rows around it kept.
func TestBadLinesSkipped(t *testing.T) {
	st := newStick(t, true)
	s := openStore(t, st, fakeClock(at()))
	if _, err := s.Append(okRow(1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	f, err := os.OpenFile(filepath.Join(st.path, slotName(0)), os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"id\":2,\"ts\":\n{\"id\":3,\"x\":1}\nnot json\n")
	_ = f.Close()
	again := openStore(t, st, fakeClock(at()))
	if id, err := again.Append(okRow(4)); err != nil || id != 2 {
		t.Fatalf("id %d %v", id, err)
	}
	rows := allRows(t, again)
	if len(rows) != 2 || rows[0].ID != 1 || rows[1].ID != 2 || again.Facts().BadLines == 0 {
		t.Fatalf("rows %d facts %+v", len(rows), again.Facts())
	}
}

// SPD1-R15: while the stick is mounted every row goes to it and the verb reads the stick's; its
// ring is bounded (no file over 16 KiB) and keeps more than memory.
func TestMirrorWhileMounted(t *testing.T) {
	st := newStick(t, true)
	s := openStore(t, st, fakeClock(at()))
	for i := 1; i <= 300; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.Rows(0, 10)
	if err != nil || p.Store != PlaceUSB || len(p.Rows) != 10 || p.Rows[0].ID != 1 || !p.More {
		t.Fatalf("page %+v %v", p.Store, err)
	}
	if rows := allRows(t, s); len(rows) != 300 {
		t.Fatalf("stick holds %d rows", len(rows))
	}
	if _, _, biggest := fileSizes(t, st.path); biggest > 16<<10 {
		t.Fatalf("a stick file of %d bytes", biggest)
	}
	if f := s.Facts(); f.ResultsStore != PlaceUSB || f.UsageStore != PlaceUSB || f.UsageResetAtBoot || f.ResultsLostAtRestart {
		t.Fatalf("facts %+v", f)
	}
}

// SPD1-R15, R16: a stick that comes later gets the rows of this run; rows whose ids the stick
// already used get new ids in memory and on the stick, so no id names two rows and the ids keep
// growing; a second look copies nothing; a stick that goes is noticed before the next write.
func TestStickArrives(t *testing.T) {
	st := newStick(t, true)
	first := openStore(t, st, fakeClock(at()))
	for i := 1; i <= 5; i++ {
		if _, err := first.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	first.Close()
	st.mounted = false // a new run, the stick not there yet
	s := openStore(t, st, fakeClock(at()))
	for i := 101; i <= 103; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	st.mounted = true
	s.Check()
	s.Check()
	wantArrived(t, allRows(t, s))
	st.mounted = false
	if id, _ := s.Append(okRow(104)); id != 9 {
		t.Fatalf("next id %d, want 9", id)
	}
	p, err := s.Rows(0, MaxPageRows)
	if err != nil || p.Store != PlaceMemory || len(p.Rows) != 4 || p.Rows[0].ID != 6 || p.Rows[3].ID != 9 {
		t.Fatalf("memory after the stick went: %+v %v", p, err)
	}
	if n, _, _ := fileSizes(t, st.path); n == 0 {
		t.Fatal("no stick files")
	}
	if rows := mustStickRows(t, st); len(rows) != 8 {
		t.Fatalf("row 104 went to a stick that was gone: %d rows there", len(rows))
	}
}

// wantArrived: the stick's 5 old rows and the run's 3, ids 1..8, the run's last.
func wantArrived(t *testing.T, rows []Row) {
	t.Helper()
	if len(rows) != 8 {
		t.Fatalf("stick has %d rows, want 8", len(rows))
	}
	for i, r := range rows {
		if r.ID != int64(i+1) {
			t.Fatalf("row %d has id %d", i, r.ID)
		}
	}
	if rows[5].TS != 101 || rows[7].TS != 103 {
		t.Fatalf("the run's rows are not last: %+v", rows[5:])
	}
}

// mustStickRows reads the stick's ring as a new store would.
func mustStickRows(t *testing.T, st *stick) []Row {
	t.Helper()
	was := st.mounted
	st.mounted = true
	defer func() { st.mounted = was }()
	d, err := st.open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	r, err := openRing(d, fileRule(), USBGeometry())
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := r.rows(0, maxRows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// mountFixture is /mnt with nmb-data/nmb below it, all of the test user.
func mountFixture(t *testing.T) (Mount, string) {
	t.Helper()
	_, parent := folder(t, "mnt")
	point := filepath.Join(parent, "nmb-data")
	for _, p := range []string{point, filepath.Join(point, "nmb")} {
		if err := os.Mkdir(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	rule := statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
	return Mount{Parent: parent, ParentRule: rule, Point: "nmb-data", PointRule: rule, Folder: "nmb", Rule: rule,
		FSType: MsdosSuperMagic, Ops: &otherDevice{Ops: sysOps()}, Statfs: fakeStatfs(MsdosSuperMagic)}, parent
}

// SPD1-R15 (D7, round 2, F6): the stick folder is taken only on another device than /mnt, on a
// vfat file system, and never through a link at the mount point.
func TestMountChecks(t *testing.T) {
	m, parent := mountFixture(t)
	d, err := m.Open()
	if err != nil {
		t.Fatalf("a vfat folder on another device: %v", err)
	}
	_ = d.Close()
	cases := map[string]func(m *Mount){
		"same device": func(m *Mount) { m.Ops = sysOps() },
		"not vfat":    func(m *Mount) { m.Statfs = fakeStatfs(0xef53) },
		"no statfs":   func(m *Mount) { m.Statfs = func(int) (int64, error) { return 0, syscall.ENOSYS } },
		"missing":     func(m *Mount) { m.Folder = "gone" },
		"no FSType":   func(m *Mount) { m.FSType = 0 },
	}
	for name, mut := range cases {
		c := m
		c.Ops = &otherDevice{Ops: sysOps()}
		mut(&c)
		if d, err := c.Open(); err == nil {
			_ = d.Close()
			t.Errorf("%s: opened", name)
		}
	}
	// A link at the mount point (to a folder on the flash) is refused, not followed.
	real := filepath.Join(parent, "elsewhere")
	if err := os.Rename(filepath.Join(parent, "nmb-data"), real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(parent, "nmb-data")); err != nil {
		t.Fatal(err)
	}
	m.Ops = &otherDevice{Ops: sysOps()}
	if d, err := m.Open(); err == nil {
		_ = d.Close()
		t.Fatal("a symlinked mount point was followed")
	}
}

// RTIMG: the second file system type (the image's RAM store) is taken, and only when it is set.
func TestMountAltFSType(t *testing.T) {
	m, _ := mountFixture(t)
	alt := m
	alt.Ops, alt.Statfs, alt.AltFSType = &otherDevice{Ops: sysOps()}, fakeStatfs(TmpfsMagic), TmpfsMagic
	if d, err := alt.Open(); err != nil {
		t.Errorf("tmpfs with AltFSType: %v", err)
	} else {
		_ = d.Close()
	}
	alt.Ops, alt.AltFSType = &otherDevice{Ops: sysOps()}, 0
	if d, err := alt.Open(); err == nil {
		_ = d.Close()
		t.Error("tmpfs without AltFSType: opened")
	}
	alt.Ops, alt.FSType, alt.AltFSType = &otherDevice{Ops: sysOps()}, 0, TmpfsMagic
	if d, err := alt.Open(); err == nil {
		_ = d.Close()
		t.Error("AltFSType without FSType: opened")
	}
}

// SPD1-R17: without a stick the counters are in memory (reset at a restart: the flag); when the
// stick comes they are added to its file; no file is written anywhere else.
func TestUsageMovesToStick(t *testing.T) {
	st := newStick(t, false)
	clk := fakeClock(at())
	s := openStore(t, st, clk)
	if err := s.AddUsage("eth0.2", 1000); err != nil {
		t.Fatal(err)
	}
	if f := s.Facts(); !f.UsageResetAtBoot || f.UsageStore != PlaceMemory {
		t.Fatalf("facts %+v", f)
	}
	if n, _, _ := fileSizes(t, st.path); n != 0 {
		t.Fatal("a file was written while the stick was not mounted")
	}
	st.mounted = true
	prev := Usage{}
	prev.add("eth0.2", 500, at(), Period{Kind: "month", ResetDay: 1})
	d, _ := st.open()
	if err := writeUsage(d, stickUsageRule(), prev); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	s.Check()
	p, err := s.Rows(0, 1)
	if err != nil || p.Usage.DayBytes != 1500 || p.Usage.Links[0].PeriodBytes != 1500 {
		t.Fatalf("usage %+v %v", p.Usage, err)
	}
	if f := s.Facts(); f.UsageResetAtBoot || f.UsageStore != PlaceUSB {
		t.Fatalf("facts %+v", f)
	}
	clk.Advance(24 * time.Hour)
	wantNextDay(t, s)
}

// wantNextDay: a day later the day counter starts again and the period goes on; a bad link name
// is not counted.
func wantNextDay(t *testing.T, s *Store) {
	t.Helper()
	if err := s.AddUsage("eth0.2", 7); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Rows(0, 1)
	if p.Usage.DayBytes != 7 || p.Usage.PeriodBytes != 1507 {
		t.Fatalf("after a day: %+v", p.Usage)
	}
	for _, bad := range []string{"", "eth0/1", "-x", strings.Repeat("a", 16)} {
		if err := s.AddUsage(bad, 1); err == nil {
			t.Errorf("link %q counted", bad)
		}
	}
}

func stickUsageRule() statefile.FileRule {
	r := fileRule()
	r.MaxBytes = usageMaxBytes
	return r
}

// SPD1-R17 (D8): the windows. A month period starts on its reset day; before 2020 the clock is
// not set and the bytes are counted as unsynced only.
func TestUsageWindows(t *testing.T) {
	p := Period{Kind: "month", ResetDay: 15}
	if got := periodStart(time.Date(2026, 11, 3, 5, 0, 0, 0, time.UTC), p); !got.Equal(time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("period start %v", got)
	}
	if got := periodStart(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), p); !got.Equal(time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("period start over the year %v", got)
	}
	var u Usage
	u.add("eth0", 10, time.Unix(5, 0), p)
	if u.UnsyncedBytes != 10 || u.DayBytes != 0 || len(u.Links) != 0 {
		t.Errorf("unsynced %+v", u)
	}
	// unsynced to synced: the first synced add starts the windows, the unsynced bytes stay apart
	u.add("eth0", 3, at(), p)
	if u.UnsyncedBytes != 10 || u.DayBytes != 3 || u.PeriodBytes != 3 || u.DayStartTS != dayStart(at()).UnixMilli() {
		t.Errorf("after the clock was set %+v", u)
	}
	for i := range 10 {
		u.add("l"+strings.Repeat("x", i), 1, at(), p)
	}
	if len(u.Links) != maxUsageLinks || u.DayBytes != 13 || !u.valid() {
		t.Errorf("links %d day %d", len(u.Links), u.DayBytes)
	}
	u.Links[0].Link = "bad/link"
	if u.valid() {
		t.Error("a bad link name read back as valid")
	}
}

// SPD1-R17 (round 2, F3): windows only move forward. A 40-minute step back over the period's start
// keeps what was counted; a step forward of days starts a new day (and a new day period).
func TestUsageClockSteps(t *testing.T) {
	month := Period{Kind: "month", ResetDay: 1}
	var u Usage
	t0 := time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC)
	u.add("eth0.2", 1_000_000_000, t0, month)
	u.add("eth0.2", 1, t0.Add(-40*time.Minute), month) // NTP steps back to Oct 31
	u.add("eth0.2", 1, t0.Add(time.Minute), month)
	if u.PeriodBytes != 1_000_000_002 || u.DayBytes != 1_000_000_002 || u.DayStartTS != dayStart(t0).UnixMilli() {
		t.Fatalf("after a step back: %+v", u)
	}
	u.add("eth0.2", 5, t0.Add(3*24*time.Hour), month)
	if u.DayBytes != 5 || u.PeriodBytes != 1_000_000_007 {
		t.Fatalf("after a step of days: %+v", u)
	}
	day := Period{Kind: "day"}
	var d Usage
	d.add("eth0", 9, t0, day)
	d.add("eth0", 1, t0.Add(48*time.Hour), day)
	if d.DayBytes != 1 || d.PeriodBytes != 1 {
		t.Fatalf("day period after two days: %+v", d)
	}
}

// wantConsecutive: at least 20 rows kept, ending with id last, each id one above the one before.
func wantConsecutive(t *testing.T, rows []Row, last int64) {
	t.Helper()
	if len(rows) < 20 || rows[len(rows)-1].ID != last {
		t.Fatalf("%d rows kept", len(rows))
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].ID != rows[i-1].ID+1 {
			t.Fatalf("ids not in order at %d", i)
		}
	}
}

// SPD1-R17 (round 3, N2): a wrong step forward (to 2030) and back (to 2026) does not freeze the
// windows for years: they move back to the windows that hold now and keep what was counted; the
// 40-minute step back still keeps the current day.
func TestUsageWrongStepForward(t *testing.T) {
	month := Period{Kind: "month", ResetDay: 1}
	var u Usage
	u.add("eth0", 100, at(), month)
	future := time.Date(2030, 6, 1, 12, 0, 0, 0, time.UTC)
	u.add("eth0", 10, future, month)
	if u.DayBytes != 10 || u.PeriodBytes != 10 {
		t.Fatalf("in 2030: %+v", u)
	}
	back := at().Add(time.Hour)
	u.add("eth0", 1, back, month)
	if u.DayStartTS != dayStart(back).UnixMilli() || u.PeriodStartTS != periodStart(back, month).UnixMilli() ||
		u.DayBytes != 11 || u.PeriodBytes != 11 || u.Links[0].DayBytes != 11 {
		t.Fatalf("back in 2026: %+v", u)
	}
	u.add("eth0", 1, back.Add(24*time.Hour), month)
	if u.DayBytes != 1 || u.PeriodBytes != 12 {
		t.Fatalf("the next day rolls again: %+v", u)
	}
	var v Usage
	t0 := time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC)
	v.add("eth0", 5, t0, month)
	v.add("eth0", 1, t0.Add(-40*time.Minute), month)
	if v.DayStartTS != dayStart(t0).UnixMilli() || v.PeriodBytes != 6 {
		t.Fatalf("a 40-minute step back: %+v", v)
	}
}
