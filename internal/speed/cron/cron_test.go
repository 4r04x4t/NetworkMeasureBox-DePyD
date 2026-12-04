package cron

import (
	"testing"
	"time"

	tclock "nmb/internal/testbed/clock"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := tclock.LoadZone(name)
	if err != nil {
		t.Fatalf("zone %s: %v", name, err)
	}
	return loc
}

func mustParse(t *testing.T, expr string) Spec {
	t.Helper()
	s, err := Parse(expr)
	if err != nil {
		t.Fatalf("Parse(%q): %v", expr, err)
	}
	return s
}

func TestParseRefuses(t *testing.T) {
	for _, e := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *",
		"* * * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "-1 * * * *", "1,,2 * * * *", "*/61 * * * *", "001 * * * *",
		"@hourly", "+1 * * * *"} {
		if _, err := Parse(e); err == nil {
			t.Errorf("Parse(%q) took it", e)
		}
	}
}

// TestPresets: every preset the page offers parses (web/general/pages/automation/page.js).
func TestPresets(t *testing.T) {
	for _, e := range []string{"*/15 * * * *", "*/30 * * * *", "0 * * * *", "0 */2 * * *", "0 */4 * * *", "0 */6 * * *", "0 */12 * * *", "0 3 * * *"} {
		mustParse(t, e)
	}
}

func TestNextBasic(t *testing.T) {
	utc := time.UTC
	at := time.Date(2026, 12, 4, 10, 7, 30, 0, utc)
	cases := []struct {
		expr string
		want time.Time
	}{
		{"*/15 * * * *", time.Date(2026, 12, 4, 10, 15, 0, 0, utc)},
		{"0 * * * *", time.Date(2026, 12, 4, 11, 0, 0, 0, utc)},
		{"0 3 * * *", time.Date(2026, 12, 5, 3, 0, 0, 0, utc)},
		{"7 10 * * *", time.Date(2026, 12, 5, 10, 7, 0, 0, utc)}, // strictly after: 10:07 has passed
		{"0 0 * * 7", time.Date(2026, 12, 6, 0, 0, 0, 0, utc)},   // 7 is Sunday
		{"0 0 1 * 1", time.Date(2026, 12, 7, 0, 0, 0, 0, utc)},   // both restricted: either day
		{"0 0 29 2 *", time.Date(2028, 2, 29, 0, 0, 0, 0, utc)},
		{"5/20 * * * *", time.Date(2026, 12, 4, 10, 25, 0, 0, utc)},
	}
	for _, c := range cases {
		got, ok := mustParse(t, c.expr).Next(at, utc)
		if !ok || !got.Equal(c.want) {
			t.Errorf("%q: got %v %v, want %v", c.expr, got, ok, c.want)
		}
	}
	if _, ok := mustParse(t, "0 0 31 2 *").Next(at, utc); ok {
		t.Error("31 February ticked")
	}
}

// TestDSTSpringForward: 02:30 does not exist on 2026-03-29 in Berlin: no tick that day.
func TestDSTSpringForward(t *testing.T) {
	loc := zone(t, "Europe/Berlin")
	s := mustParse(t, "30 2 * * *")
	got, ok := s.Next(time.Date(2026, 3, 29, 1, 0, 0, 0, loc), loc)
	want := time.Date(2026, 3, 30, 2, 30, 0, 0, loc)
	if !ok || !got.Equal(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	h := mustParse(t, "0 * * * *")
	got, _ = h.Next(time.Date(2026, 3, 29, 1, 30, 0, 0, loc), loc)
	if got.Hour() != 3 || got.Sub(time.Date(2026, 3, 29, 1, 30, 0, 0, loc)) != 30*time.Minute {
		t.Fatalf("hourly across the jump: %v", got)
	}
}

// TestDSTFallBack: 02:30 exists twice on 2026-10-25 in Berlin: one tick.
func TestDSTFallBack(t *testing.T) {
	loc := zone(t, "Europe/Berlin")
	s := mustParse(t, "30 2 * * *")
	first, ok := s.Next(time.Date(2026, 10, 25, 0, 0, 0, 0, loc), loc)
	if !ok || first.Hour() != 2 || first.Minute() != 30 {
		t.Fatalf("first: %v", first)
	}
	second, _ := s.Next(first, loc)
	if second.Day() != 26 {
		t.Fatalf("the repeated 02:30 ticked again: %v", second)
	}
	q := mustParse(t, "*/15 * * * *")
	n := 0
	for at := time.Date(2026, 10, 25, 1, 59, 0, 0, loc); n < 20; n++ {
		next, _ := q.Next(at, loc)
		if next.Sub(at) <= 0 {
			t.Fatal("not after")
		}
		if next.Hour() == 3 {
			if n != 4 { // 02:00 02:15 02:30 02:45 once each, then 03:00
				t.Fatalf("%d ticks in the repeated hour, want 4", n)
			}
			return
		}
		at = next
	}
	t.Fatal("no 03:00")
}

func TestShortestGap(t *testing.T) {
	from := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for expr, want := range map[string]time.Duration{"*/15 * * * *": 15 * time.Minute, "0 * * * *": time.Hour, "0,10 3 * * *": 10 * time.Minute} {
		if got, ok := mustParse(t, expr).ShortestGap(from, time.UTC); !ok || got != want {
			t.Errorf("%q: %v %v, want %v", expr, got, ok, want)
		}
	}
	if _, ok := mustParse(t, "0 0 29 2 *").ShortestGap(from, time.UTC); ok {
		t.Error("a gap from one tick")
	}
}

func FuzzParseNext(f *testing.F) {
	for _, s := range []string{"0 * * * *", "*/7 1-5 */3 2,4 0-7", "59 23 31 12 7", "1-2/1 * * * *"} {
		f.Add(s)
	}
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, expr string) {
		s, err := Parse(expr)
		if err != nil {
			return
		}
		if next, ok := s.Next(at, time.UTC); ok && !next.After(at) {
			t.Fatalf("%q: %v not after %v", expr, next, at)
		}
	})
}

// A zone whose DST moves the clock by 30 minutes (Lord Howe): hourly ticks stay one an hour.
func TestDSTHalfHourZone(t *testing.T) {
	loc := zone(t, "Australia/Lord_Howe")
	s := mustParse(t, "0 * * * *")
	at := time.Date(2026, 4, 4, 22, 0, 0, 0, loc)
	for i := 0; i < 8; i++ {
		next, ok := s.Next(at, loc)
		if !ok || next.Minute() != 0 || !next.After(at) {
			t.Fatalf("tick %d: %v", i, next)
		}
		at = next
	}
}
