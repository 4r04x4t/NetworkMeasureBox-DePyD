package speedstore

import (
	"errors"
	"testing"
	"time"
)

// M04A-R9, D8, round 2 B1: the view rolls to now's windows without writing; a window counted in
// memory only since after it began is not known (a restart or a detach forgets what came before);
// nothing is known before the clock is set or when the stick's usage file was refused.
func TestUsageView(t *testing.T) {
	clk := fakeClock(time.Date(2026, 11, 23, 23, 0, 0, 0, time.UTC))
	st, err := Open(Options{Clock: clk, Period: func() Period { return Period{Kind: "day"} }})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddUsage("wan0", 500); err != nil {
		t.Fatal(err)
	}
	u, tr := st.UsageView()
	if tr.PeriodKnown || tr.DayKnown || tr.Reason != UntrustedSinceStart || u.DayBytes != 500 || len(u.Links) != 1 {
		t.Fatalf("view after the start %+v %+v", u, tr)
	}
	u.Links[0].DayBytes = 7 // a copy
	clk.Advance(2 * time.Hour)
	u, tr = st.UsageView()
	if !tr.PeriodKnown || !tr.DayKnown || tr.Reason != "" || u.DayBytes != 0 || u.Links[0].DayBytes != 0 {
		t.Errorf("next day %+v %+v", u, tr)
	}
	if p, _ := st.Rows(0, 1); p.Usage.DayBytes != 500 {
		t.Errorf("the view wrote: %+v", p.Usage)
	}
}

// D8: nothing is known before the clock is set or when the stick's usage file was refused.
func TestUsageViewUntrusted(t *testing.T) {
	st, err := Open(Options{Clock: fakeClock(at())})
	if err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.errs[CodeStickUsage] = true
	st.mu.Unlock()
	if _, tr := st.UsageView(); tr.PeriodKnown || tr.Reason != UntrustedStickRefused {
		t.Errorf("trusted with the stick's file refused: %+v", tr)
	}
	early, _ := Open(Options{Clock: fakeClock(time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC))})
	if _, tr := early.UsageView(); tr.DayKnown || tr.Reason != UntrustedClock {
		t.Errorf("trusted before the clock was set: %+v", tr)
	}
}

// Round 2 B1: a month period counted since a start on its 23rd is not known until the next
// period, although the day is known from the next day on.
func TestUsageViewMonth(t *testing.T) {
	clk := fakeClock(time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC))
	st, _ := Open(Options{Clock: clk})
	clk.Advance(24 * time.Hour)
	if _, tr := st.UsageView(); tr.PeriodKnown || !tr.DayKnown {
		t.Errorf("next day of a month period: %+v", tr)
	}
	clk.Advance(9 * 24 * time.Hour) // 3 December: the period from 1 December began after the start
	if _, tr := st.UsageView(); !tr.PeriodKnown || !tr.DayKnown {
		t.Errorf("next month: %+v", tr)
	}
}

// M04A-R7 (M-04 3.6.1): an error row with reason partial keeps the measured direction; any other
// non-ok row still carries no measured value.
func TestPartialRowKeepsItsValue(t *testing.T) {
	v := int64(10)
	partial, other := "partial", "timeout"
	ok := Row{TS: 1, Trigger: "manual", Status: "error", Engine: "iperf3", ReasonCode: &partial, DownBps: &v}
	if err := ok.Prepare(); err != nil {
		t.Errorf("partial: %v", err)
	}
	bad := ok
	bad.ReasonCode = &other
	if err := bad.Prepare(); !errors.Is(err, ErrBadRow) {
		t.Errorf("timeout with a value: %v", err)
	}
	skipped := ok
	skipped.Status = "skipped_busy"
	if err := skipped.Prepare(); !errors.Is(err, ErrBadRow) {
		t.Errorf("skipped partial with a value: %v", err)
	}
}

// Round 2 B1: counters on the stick are whole; after the stick is gone they live in memory from
// then on and are not known until the stick is back.
func TestUsageViewStickDetach(t *testing.T) {
	st := newStick(t, true)
	clk := fakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) // opened as the period begins
	s := openStore(t, st, clk)
	if _, tr := s.UsageView(); !tr.PeriodKnown || !tr.DayKnown {
		t.Fatalf("on the stick: %+v", tr)
	}
	clk.Advance(10 * time.Hour)
	st.mounted = false
	s.Check()
	if _, tr := s.UsageView(); tr.PeriodKnown || tr.DayKnown || tr.Reason != UntrustedSinceStart {
		t.Errorf("after the detach: %+v", tr)
	}
	st.mounted = true
	s.Check()
	if _, tr := s.UsageView(); !tr.PeriodKnown || !tr.DayKnown {
		t.Errorf("the stick is back: %+v", tr)
	}
}

// syncFlag is a kernel clock-sync state the tests switch (routerd.ClockSynced's shape).
type syncFlag struct{ synced, known bool }

func (f *syncFlag) state() (synced, known bool) { return f.synced, f.known }

// Round 3 B1 (the checker's repro): the board has no RTC, sysfixtime set the boot clock to
// 2026-10-28 09:00 (the newest file in /etc), the store opened then, and NTP stepped to
// 2026-11-24 12:00. The month and the day were not counted whole: neither is known.
func TestUsageViewStaleBootClock(t *testing.T) {
	clk := fakeClock(time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC))
	sync := &syncFlag{known: true}
	st, err := Open(Options{Clock: clk, Synced: sync.state})
	if err != nil {
		t.Fatal(err)
	}
	if _, tr := st.UsageView(); tr.PeriodKnown || tr.DayKnown || tr.Reason != UntrustedClock {
		t.Fatalf("known before the sync: %+v", tr)
	}
	if err := st.AddUsage("wan0", 100); err != nil {
		t.Fatal(err)
	}
	clk.Advance(90 * time.Second)
	clk.StepWall(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).Sub(clk.Wall()))
	sync.synced = true
	_, tr := st.UsageView()
	if tr.PeriodKnown || tr.DayKnown || tr.Reason != UntrustedSinceStart {
		t.Fatalf("a stale boot clock made the windows whole: %+v", tr)
	}
	if want := time.Date(2026, 11, 24, 11, 58, 30, 0, time.UTC); !st.memSince.Equal(want) {
		t.Errorf("memSince %v, want the synced wall less the monotonic time since the open %v", st.memSince, want)
	}
	clk.Advance(24 * time.Hour) // the next day was counted whole, the month not
	if _, tr := st.UsageView(); tr.PeriodKnown || !tr.DayKnown {
		t.Errorf("next day %+v", tr)
	}
}

// Round 3 B1: an open while the kernel's state is not known (the call refused) or unsynced
// holds every window unknown; a sync on the first of the month at 00:00:10
// after an open 10 s earlier makes the windows whole.
func TestUsageViewOpenUnsyncedThenSync(t *testing.T) {
	clk := fakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	sync := &syncFlag{synced: true}
	st, _ := Open(Options{Clock: clk, Synced: sync.state})
	if _, tr := st.UsageView(); tr.PeriodKnown || tr.Reason != UntrustedClock {
		t.Fatalf("synced but not known taken as synced: %+v", tr)
	}
	sync.known, sync.synced = true, false
	if err := st.AddUsage("wan0", 100); err != nil {
		t.Fatal(err)
	}
	if !st.memSince.IsZero() {
		t.Fatalf("memSince %v taken before the sync", st.memSince)
	}
	clk.Advance(10 * time.Second)
	sync.synced = true
	if _, tr := st.UsageView(); !tr.PeriodKnown || !tr.DayKnown || tr.Reason != "" {
		t.Errorf("after the sync %+v (memSince %v)", tr, st.memSince)
	}
}
