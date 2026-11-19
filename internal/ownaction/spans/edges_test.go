package spans

import (
	"math"
	"reflect"
	"testing"
)

// computeOne runs Compute with the spec graces on [t0-h, t0].
func computeOne(t *testing.T, rows []Row, legacy []int64) Spans {
	t.Helper()
	got, err := Compute(rows, legacy, Boundary{}, t0-h, t0, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// T-C07-30 (review round 1, B1): upper start bound, each row alone.
func TestT_C07_30_StartBound(t *testing.T) {
	to := t0
	in := computeOne(t, []Row{{Start: to + 5_000, End: to + 6_000, MaxOpen: 1}}, nil)
	if !reflect.DeepEqual(in, Spans{{to, to + 6_000 + 120_000}}) {
		t.Errorf("row at to+grace_before: %v", in)
	}
	for _, start := range []int64{to + 5_001, to + h} {
		if got := computeOne(t, []Row{{Start: start, End: start + 1_000, MaxOpen: 1}}, nil); len(got) != 0 {
			t.Errorf("row starting at %d after to counted: %v", start-to, got)
		}
	}
	// minor b: an open row begun within GraceBefore after to is covered
	open := computeOne(t, []Row{{Start: to + 3_000, Open: true, MaxOpen: h}}, nil)
	if !reflect.DeepEqual(open, Spans{{to - 2_000, to + 3_000 + 120_000}}) {
		t.Errorf("open row just after to: %v", open)
	}
}

// T-C07-30 (review round 1, B2): a closed window ending within GraceAfter
// before from overlaps [from, to] through its grace.
func TestT_C07_30_EndBound(t *testing.T) {
	from := t0 - h
	for _, end := range []int64{from - 1, from - 60_000, from - 120_000} {
		got := computeOne(t, []Row{{Start: end - 1_000, End: end, MaxOpen: 1}}, nil)
		if !reflect.DeepEqual(got, Spans{{end - 6_000, end + 120_000}}) {
			t.Errorf("end at from-%d: %v", from-end, got)
		}
	}
	if got := computeOne(t, []Row{{Start: from - 130_000, End: from - 120_001, MaxOpen: 1}}, nil); len(got) != 0 {
		t.Errorf("end at from-120001 counted: %v", got)
	}
}

// T-C07-34 (review round 1, B3 and minor a): legacy range edges.
func TestT_C07_34_LegacyRange(t *testing.T) {
	from, to := t0-h, t0
	for _, ts := range []int64{from - 30_000, from - 1, to + 1, to + 180_000} {
		if got := computeOne(t, nil, []int64{ts}); !reflect.DeepEqual(got, Spans{{ts - 180_000, ts + 30_000}}) {
			t.Errorf("legacy at %d: %v", ts-from, got)
		}
	}
	for _, ts := range []int64{from - 30_001, from - 300_001, to + 180_001, to + 1_800_001} {
		if got := computeOne(t, nil, []int64{ts}); len(got) != 0 {
			t.Errorf("legacy outside range at %d counted: %v", ts-from, got)
		}
	}
}

// Minors c, d, h, and the cut off-by-one: defensive branches.
func TestT_C07_30_Defensive(t *testing.T) {
	if got := computeOne(t, []Row{{Start: t0 - 1_000, End: t0, MaxOpen: -1}}, nil); len(got) != 0 {
		t.Errorf("negative MaxOpen kept: %v", got)
	}
	got, _ := Compute([]Row{{Start: t0, End: t0 + 1, MaxOpen: 1}}, nil, Boundary{}, t0+1, t0, DefaultConfig())
	if len(got) != 0 {
		t.Errorf("to < from: %v", got)
	}
	if addSat(math.MaxInt64-1, 10) != math.MaxInt64 || addSat(math.MinInt64+1, -10) != math.MinInt64 {
		t.Error("addSat not saturating")
	}
	ext, err := Compute([]Row{{Start: math.MaxInt64 - 10, Open: true, MaxOpen: h}}, nil, Boundary{},
		math.MaxInt64-100, math.MaxInt64, DefaultConfig())
	if err != nil || !reflect.DeepEqual(ext, Spans{{math.MaxInt64 - 5_010, math.MaxInt64}}) {
		t.Errorf("extreme open row: %v %v", ext, err)
	}
	if got := Subtract(Span{0, 100}, []Span{{10, 99}}); !reflect.DeepEqual(got, Spans{{0, 10}, {99, 100}}) {
		t.Errorf("Subtract 1 ms remainder: %v", got)
	}
}
