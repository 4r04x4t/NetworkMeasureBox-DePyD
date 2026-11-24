package speedstore

import (
	"errors"
	"testing"
	"time"
)

// M04A-R9, D8: the view rolls to now's windows without writing, and is not trusted before the
// clock is set or when the stick's usage file was refused.
func TestUsageView(t *testing.T) {
	clk := fakeClock(time.Date(2026, 11, 23, 23, 0, 0, 0, time.UTC))
	st, err := Open(Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddUsage("wan0", 500); err != nil {
		t.Fatal(err)
	}
	u, ok := st.UsageView()
	if !ok || u.DayBytes != 500 || len(u.Links) != 1 || u.Links[0].PeriodBytes != 500 {
		t.Fatalf("view %+v %v", u, ok)
	}
	u.Links[0].DayBytes = 7 // a copy
	clk.Advance(2 * time.Hour)
	u, ok = st.UsageView()
	if !ok || u.DayBytes != 0 || u.Links[0].DayBytes != 0 || u.PeriodBytes != 500 {
		t.Errorf("next day %+v", u)
	}
	if p, _ := st.Rows(0, 1); p.Usage.DayBytes != 500 {
		t.Errorf("the view wrote: %+v", p.Usage)
	}
	st.mu.Lock()
	st.errs[CodeStickUsage] = true
	st.mu.Unlock()
	if _, ok := st.UsageView(); ok {
		t.Error("trusted with the stick's file refused")
	}
	early, _ := Open(Options{Clock: fakeClock(time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC))})
	if _, ok := early.UsageView(); ok {
		t.Error("trusted before the clock was set")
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
