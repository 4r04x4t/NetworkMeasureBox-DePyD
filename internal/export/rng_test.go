package export

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
)

type rangeInput struct {
	From, To, Days, Hours string
	Now                   int64 `json:"now_ms"`
	Default               int64 `json:"default_span_ms"`
}

// T-RANGE. REQ-RE-0297, REQ-CL-0017, KF-0406, KF-0289: Python's three range vectors, both
// forms, bounds, the three time forms, non-ASCII digits, nan, inf and a 65-byte value
// (spec/vectors/export/range.json).
func TestREQRE0297_KF0406_RangeVectors(t *testing.T) {
	for _, v := range loadVectors(t, "range", "range", 35) {
		var in rangeInput
		decode(t, v.ID, v.Input, &in)
		got, err := ParseRange(Query{From: in.From, To: in.To, Days: in.Days, Hours: in.Hours}, in.Now, in.Default)
		if v.Expect.Error != "" {
			if !errors.Is(err, ErrRange) || !strings.HasSuffix(err.Error(), ": "+v.Expect.Error) {
				t.Errorf("%s: got %+v, %v; want refusal %s", v.ID, got, err, v.Expect.Error)
			}
			if got != (Range{}) {
				t.Errorf("%s: a refused range must be empty, got %+v", v.ID, got)
			}
			continue
		}
		var want struct {
			Start int64 `json:"start_ms"`
			End   int64 `json:"end_ms"`
			Asked bool
		}
		decode(t, v.ID, v.Expect.Output, &want)
		if err != nil || got != (Range{Start: want.Start, End: want.End, Asked: want.Asked}) {
			t.Errorf("%s: got %+v, %v; want %+v", v.ID, got, err, want)
		}
	}
}

// T-RANGE: the clock and the default given by the caller are checked too, and a relative range
// near the epoch does not go below 0.
func TestREQRE0297_RangeEdges(t *testing.T) {
	for _, now := range []int64{-1, maxISOMs + 1, math.MinInt64, math.MaxInt64} {
		if _, err := ParseRange(Query{}, now, DefaultDay); !errors.Is(err, ErrRange) {
			t.Errorf("now %d accepted", now)
		}
	}
	if _, err := ParseRange(Query{}, 1000, -1); !errors.Is(err, ErrRange) {
		t.Error("a negative default span accepted")
	}
	for _, q := range []Query{{}, {Days: "3650"}, {Hours: "87600"}} {
		r, err := ParseRange(q, 1000, DefaultDay)
		if err != nil || r.Start != 0 || r.End != 1000 {
			t.Errorf("%+v at now 1000: %+v, %v; want 0..1000", q, r, err)
		}
	}
	if KindPing.DefaultSpan() != DefaultDay || KindOutages.DefaultSpan() != DefaultDay ||
		KindSpeed.DefaultSpan() != DefaultEverything || KindSpeedDetailed.DefaultSpan() != DefaultEverything ||
		KindEvents.DefaultSpan() != DefaultEverything {
		t.Error("default spans: ping and outages 24 h, the others everything")
	}
}

// T-RANGE-CAP. REQ-CL-0143, KF-0111: the ping export is cut to 31 days without a session and
// 120 with one; the end stays, the start moves; a shorter range is not touched.
func TestREQCL0143_PingCap(t *testing.T) {
	const now = 1_794_300_000_000
	all := Range{Start: 0, End: now, Asked: true}
	if got := all.Cap(PingCapDays(false)); got != (Range{Start: now - 31*msPerDay, End: now, Asked: true}) {
		t.Errorf("public cap: %+v", got)
	}
	if got := all.Cap(PingCapDays(true)); got != (Range{Start: now - 120*msPerDay, End: now, Asked: true}) {
		t.Errorf("session cap: %+v", got)
	}
	short := Range{Start: now - 31*msPerDay, End: now}
	if got := short.Cap(31); got != short {
		t.Errorf("a range of exactly 31 days was cut: %+v", got)
	}
	extreme := []Range{{Start: math.MinInt64, End: math.MaxInt64}, {Start: math.MinInt64, End: math.MinInt64 + 5},
		{Start: 5, End: 1}}
	for _, r := range extreme {
		for _, days := range []int64{math.MinInt64, -1, 0, 1, 31, maxCapDays, maxCapDays + 1, math.MaxInt64} {
			got := r.Cap(days)
			if got.End != r.End || got.Start < r.Start {
				t.Errorf("%+v cap %d = %+v: the end must stay and the start never move back", r, days, got)
			}
		}
	}
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.csv$`)
var safeHeader = regexp.MustCompile(`^[0-9]+-[0-9]+$`)

// T-NAME. REQ-CL-0017, REQ-CL-0201, KF-0128, KF-0289: the file name says the kind and the range,
// in a neutral form (spec/vectors/export/file-name.json).
func TestREQCL0017_FileNameVectors(t *testing.T) {
	kinds := map[string]Kind{"ping": KindPing, "speed": KindSpeed, "speed_detailed": KindSpeedDetailed,
		"outages": KindOutages, "events": KindEvents}
	for _, v := range loadVectors(t, "file-name", "file_name", 8) {
		var in struct {
			Kind  string
			Start int64 `json:"start_ms"`
			End   int64 `json:"end_ms"`
			Now   int64 `json:"now_ms"`
			Asked bool
		}
		var want struct{ Name string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		got, ok := FileName(kinds[in.Kind], Range{Start: in.Start, End: in.End, Asked: in.Asked}, in.Now)
		if !ok || got != want.Name || !safeName.MatchString(got) {
			t.Errorf("%s: %q, %v; want %q", v.ID, got, ok, want.Name)
		}
	}
	if _, ok := FileName(Kind(0), Range{}, 0); ok {
		t.Error("an unknown kind has a file name")
	}
	if _, ok := FileName(KindPing, Range{Start: -1, End: 5, Asked: true}, 0); ok {
		t.Error("a range before 1970 has a file name")
	}
	if got := RangeHeader(Range{Start: 5, End: 9}); got != "5-9" {
		t.Errorf("RangeHeader = %q", got)
	}
}

// T-NAME. REQ-CL-0017 (security, RT-EXP-1 5.3): CR, LF, quotes and long values in any range
// parameter are refused, so nothing of a request reaches the file name or the range header.
func TestREQCL0017_NoRequestByteReachesAHeader(t *testing.T) {
	hostile := []string{"\r\nSet-Cookie: a=b", "5\r\n", "5\n", "\"", "5\";x=\"", "../../etc", "%0d%0a", "5 ", "\x00",
		strings.Repeat("9", 200), "2026-11-01\r", "2026-11-01T10:00:00Z\n", "7\t"}
	for _, h := range hostile {
		for _, q := range []Query{{From: h}, {To: h}, {Days: h}, {Hours: h}} {
			if r, err := ParseRange(q, 1_794_300_000_000, DefaultDay); !errors.Is(err, ErrRange) {
				t.Errorf("%q accepted as %+v", h, r)
			}
		}
	}
}

// F-RANGE. REQ-RE-0297: the parser never panics; an accepted range lies in 1970..9999 with
// start <= end, and its file name and header hold safe characters only.
func FuzzRange(f *testing.F) {
	f.Add("2026-11-01", "2026-11-01", "", "", int64(1_794_300_000_000), int64(DefaultDay))
	f.Add("5", "9", "", "", int64(0), int64(0))
	f.Add("", "", "7", "", int64(1_794_300_000_000), int64(0))
	f.Add("", "", "", "0.01", int64(5), int64(1))
	f.Add("2026-11-01T12:00:00.5+02:00", "9999-12-31T23:59:59Z", "", "", int64(maxISOMs), int64(math.MaxInt64))
	f.Add("0001-01-01", "9999-12-31", "nan", "inf", int64(-1), int64(-1))
	f.Fuzz(func(t *testing.T, from, to, days, hours string, now, def int64) {
		r, err := ParseRange(Query{From: from, To: to, Days: days, Hours: hours}, now, def)
		if err != nil {
			if !errors.Is(err, ErrRange) || r != (Range{}) {
				t.Fatalf("refusal %v with %+v", err, r)
			}
			return
		}
		if r.Start < 0 || r.Start > r.End || r.End > maxISOMs {
			t.Fatalf("accepted %+v", r)
		}
		capped := r.Cap(PingCapDays(false))
		if capped.End != r.End || capped.Start < r.Start || capped.End-capped.Start > 31*msPerDay {
			t.Fatalf("cap of %+v = %+v", r, capped)
		}
		name, ok := FileName(KindSpeedDetailed, r, now)
		if !ok || !safeName.MatchString(name) || !safeHeader.MatchString(RangeHeader(r)) {
			t.Fatalf("name %q, %v, header %q", name, ok, RangeHeader(r))
		}
	})
}
