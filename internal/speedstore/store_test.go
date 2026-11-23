package speedstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// SPD1-R14, R16: the run folder's ring stays within 2 slots of 6 KiB however many rows come; the
// oldest go first, the newest are kept in order, ids grow by one and survive a reopen.
func TestRAMRingBoundedByBytes(t *testing.T) {
	run, path := folder(t, "nmbd")
	clk := fakeClock(at())
	s := openStore(t, run, nil, clk)
	for i := 1; i <= 200; i++ {
		id, err := s.Append(okRow(int64(i)))
		if err != nil || id != int64(i) {
			t.Fatalf("append %d: id %d %v", i, id, err)
		}
	}
	n, total, biggest := fileSizes(t, path)
	if n != 2 || total > 12<<10 || biggest > 6<<10 {
		t.Fatalf("%d files, %d bytes, biggest %d", n, total, biggest)
	}
	wantConsecutive(t, allRows(t, s), 200)
	s.Close()
	again := openStore(t, run, nil, clk)
	if id, err := again.Append(okRow(201)); err != nil || id != 201 {
		t.Fatalf("after reopen: id %d %v", id, err)
	}
	if f := again.Facts(); f.ResultsStore != PlaceRAM || !f.UsageResetAtBoot || f.UsageStore != PlaceRAM {
		t.Fatalf("facts %+v", f)
	}
}

// SPD1-R14: a torn or foreign line is skipped and counted, the rows around it are kept.
func TestBadLinesSkipped(t *testing.T) {
	run, path := folder(t, "nmbd")
	s := openStore(t, run, nil, fakeClock(at()))
	if _, err := s.Append(okRow(1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	f, err := os.OpenFile(filepath.Join(path, slotName(0)), os.O_APPEND|os.O_WRONLY, 0) // #nosec G304 -- a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"id\":2,\"ts\":\n{\"id\":3,\"x\":1}\nnot json\n")
	_ = f.Close()
	again := openStore(t, run, nil, fakeClock(at()))
	if _, err := again.Append(okRow(4)); err != nil {
		t.Fatal(err)
	}
	rows := allRows(t, again)
	if len(rows) != 2 || rows[0].ID != 1 || rows[1].ID != 2 || again.Facts().BadLines == 0 {
		t.Fatalf("rows %d facts %+v", len(rows), again.Facts())
	}
}

// SPD1-R15: while the stick is mounted every row goes to both rings and the verb reads the
// stick's; the stick's ring is bounded too (no file over 16 KiB).
func TestMirrorWhileMounted(t *testing.T) {
	run, _ := folder(t, "nmbd")
	st := newStick(t, true)
	s := openStore(t, run, st, fakeClock(at()))
	for i := 1; i <= 120; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.Rows(0, 10)
	if err != nil || p.Store != PlaceUSB || len(p.Rows) != 10 || p.Rows[0].ID != 1 || !p.More {
		t.Fatalf("page %+v %v", p.Store, err)
	}
	if rows := allRows(t, s); len(rows) != 120 {
		t.Fatalf("stick holds %d rows", len(rows))
	}
	if _, _, biggest := fileSizes(t, st.path); biggest > 16<<10 {
		t.Fatalf("a stick file of %d bytes", biggest)
	}
	if f := s.Facts(); f.ResultsStore != PlaceUSB || f.UsageStore != PlaceUSB || f.UsageResetAtBoot {
		t.Fatalf("facts %+v", f)
	}
}

// SPD1-R15, R16: a stick that comes later gets the rows of this boot; rows whose ids the stick
// already used get new ids on both sides, so no id names two rows; a second look copies nothing.
func TestStickArrives(t *testing.T) {
	run, _ := folder(t, "nmbd")
	st := newStick(t, true)
	first := openStore(t, run, st, fakeClock(at()))
	for i := 1; i <= 5; i++ {
		if _, err := first.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	first.Close()
	// A new boot: the run folder is empty, the stick is not there yet.
	run2, _ := folder(t, "nmbd")
	st.mounted = false
	s := openStore(t, run2, st, fakeClock(at()))
	for i := 101; i <= 103; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	st.mounted = true
	s.Check()
	s.Check()
	rows := allRows(t, s)
	if len(rows) != 8 {
		t.Fatalf("stick has %d rows, want 8", len(rows))
	}
	for i, r := range rows {
		if r.ID != int64(i+1) {
			t.Fatalf("row %d has id %d", i, r.ID)
		}
	}
	if rows[5].TS != 101 || rows[7].TS != 103 {
		t.Fatalf("the boot's rows are not last: %+v", rows[5:])
	}
	st.mounted = false
	s.Check()
	p, err := s.Rows(0, MaxPageRows)
	if err != nil || p.Store != PlaceRAM || len(p.Rows) != 3 || p.Rows[0].ID != 6 {
		t.Fatalf("run folder after the renumbering: %+v %v", p, err)
	}
	if id, _ := s.Append(okRow(104)); id != 9 {
		t.Fatalf("next id %d, want 9", id)
	}
}

// SPD1-R15: a stick folder on the same device as its parent is the bare mount point on the flash:
// it is never opened for writing; on another device it is.
func TestMountNeedsAnotherDevice(t *testing.T) {
	_, parent := folder(t, "mnt")
	data := filepath.Join(parent, "nmb-data")
	if err := os.Mkdir(data, 0o750); err != nil {
		t.Fatal(err)
	}
	m := Mount{Folder: data, Parent: parent, Rule: dirRule(), ParentRule: dirRule()}
	if d, err := m.Open(); err == nil {
		_ = d.Close()
		t.Fatal("a folder on the parent's device was taken as the stick")
	}
	m.Ops = &otherDevice{Ops: sysOps()}
	d, err := m.Open()
	if err != nil {
		t.Fatalf("a folder on another device: %v", err)
	}
	_ = d.Close()
	m.Folder = filepath.Join(parent, "missing")
	if _, err := m.Open(); err == nil {
		t.Fatal("a missing folder was opened")
	}
}

// SPD1-R17: without a stick the counters live in the run folder and reset at boot (the flag);
// when the stick comes they are added to its file and leave the run folder.
func TestUsageMovesToStick(t *testing.T) {
	run, path := folder(t, "nmbd")
	st := newStick(t, false)
	clk := fakeClock(at())
	s := openStore(t, run, st, clk)
	if err := s.AddUsage("eth0.2", 1000); err != nil {
		t.Fatal(err)
	}
	if f := s.Facts(); !f.UsageResetAtBoot || f.UsageStore != PlaceRAM {
		t.Fatalf("facts %+v", f)
	}
	if _, err := os.Stat(filepath.Join(path, usageName)); err != nil {
		t.Fatal("no usage file in the run folder")
	}
	// The stick already counts 500 bytes of today.
	stickDir, _ := st.openMounted(t)
	prev := Usage{}
	prev.add("eth0.2", 500, at(), Period{Kind: "month", ResetDay: 1})
	if err := writeUsage(stickDir, fileRule2(), prev); err != nil {
		t.Fatal(err)
	}
	_ = stickDir.Close()
	st.mounted = true
	s.Check()
	p, err := s.Rows(0, 1)
	if err != nil || p.Usage.DayBytes != 1500 || p.Usage.Links[0].PeriodBytes != 1500 {
		t.Fatalf("usage %+v %v", p.Usage, err)
	}
	if _, err := os.Stat(filepath.Join(path, usageName)); !os.IsNotExist(err) {
		t.Fatalf("the run folder still has the counters: %v", err)
	}
	if f := s.Facts(); f.UsageResetAtBoot || f.UsageStore != PlaceUSB {
		t.Fatalf("facts %+v", f)
	}
	clk.Advance(24 * time.Hour)
	if err := s.AddUsage("eth0.2", 7); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Rows(0, 1)
	if p.Usage.DayBytes != 7 || p.Usage.PeriodBytes != 1507 {
		t.Fatalf("after a day: %+v", p.Usage)
	}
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
	for i := range 10 {
		u.add("l"+strings.Repeat("x", i), 1, at(), p)
	}
	if len(u.Links) != maxUsageLinks || u.DayBytes != 10 || !u.valid() {
		t.Errorf("links %d day %d", len(u.Links), u.DayBytes)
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
