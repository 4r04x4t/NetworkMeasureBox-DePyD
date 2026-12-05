//go:build !router

package fulld

import (
	"testing"
	"time"

	tclock "nmb/internal/testbed/clock"
)

// "day" is the previous calendar day in the box's zone: 23 h after the spring DST change.
func TestReportDayWindow(t *testing.T) {
	loc, err := tclock.LoadZone("Europe/Berlin") // the same DST rule as the owner's zone
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 30, 0, 5, 0, 0, loc)
	start, end, ok := reportWindow(DayWindow, now, loc)
	if !ok || end-start != 23*3600*1000 || time.UnixMilli(start).In(loc).Day() != 29 {
		t.Fatalf("%v %v %v", time.UnixMilli(start).In(loc), time.UnixMilli(end).In(loc), ok)
	}
	if s, e, ok := reportWindow("24h", now, loc); !ok || e-s != 24*3600*1000 || e != now.UnixMilli() {
		t.Fatal("24h")
	}
	if _, _, ok := reportWindow("yesterday", now, loc); ok {
		t.Fatal("unknown window taken")
	}
}
