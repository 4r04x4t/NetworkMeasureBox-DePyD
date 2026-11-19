package spans

import (
	"reflect"
	"testing"
)

const (
	t0 = int64(1_767_225_600_000) // 2026-01-01T00:00:00Z, fixed
	h  = int64(3_600_000)
)

// T-C07-30 (helpers): SpanTest vectors of test_own_outages.py@ad3758c:42-46.
func TestT_C07_30_SpanHelpers(t *testing.T) {
	if got := Subtract(Span{0, 100}, []Span{{10, 20}, {50, 200}}); !reflect.DeepEqual(got, Spans{{0, 10}, {20, 50}}) {
		t.Errorf("Subtract = %v", got)
	}
	if got := Subtract(Span{0, 100}, []Span{{-5, 500}}); len(got) != 0 {
		t.Errorf("Subtract covered = %v", got)
	}
	if got := Merge([]Span{{5, 9}, {0, 6}, {20, 30}}); !reflect.DeepEqual(got, Spans{{0, 9}, {20, 30}}) {
		t.Errorf("Merge = %v", got)
	}
	if got := Merge([]Span{{0, 5}, {5, 7}}); !reflect.DeepEqual(got, Spans{{0, 7}}) {
		t.Errorf("Merge touching = %v", got)
	}
	if got := Length([]Span{{0, 10}, {5, 20}, {30, 40}}); got != 30 {
		t.Errorf("Length = %d", got)
	}
	if !Contains([]Span{{10, 20}}, 20) || !Contains([]Span{{10, 20}}, 10) || Contains([]Span{{10, 20}}, 21) {
		t.Error("Contains ends not inclusive")
	}
	if got := Merge([]Span{{9, 1}}); len(got) != 0 {
		t.Errorf("Merge invalid = %v", got)
	}
}

// T-C07-30 (Windows): grace 5 s / 120 s, merge, open windows capped.
func TestT_C07_30_Compute(t *testing.T) {
	cfg := DefaultConfig()
	rows := []Row{
		{Start: t0 + h, End: t0 + h + 60_000, MaxOpen: 30 * 60_000},
		{Start: t0 + h + 100_000, End: t0 + h + 110_000, MaxOpen: 30 * 60_000}, // overlaps the first's grace
		{Start: t0 + 3*h, Open: true, MaxOpen: 30 * 60_000},                    // capped at start+max_open
		{Start: t0 + 6*h - 60_000, Open: true, MaxOpen: 30 * 60_000},           // capped at to
	}
	got, err := Compute(rows, nil, Boundary{}, t0, t0+6*h, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := Spans{
		{t0 + h - 5_000, t0 + h + 110_000 + 120_000},
		{t0 + 3*h - 5_000, t0 + 3*h + 30*60_000 + 120_000},
		{t0 + 6*h - 65_000, t0 + 6*h + 120_000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Compute = %v, want %v", got, want)
	}
	// a window starting up to grace_before after to is covered; one later is not
	late := []Row{{Start: t0 + 5_000, End: t0 + 6_000, MaxOpen: 1}, {Start: t0 + 5_001, End: t0 + 6_000, MaxOpen: 1}}
	if got, _ := Compute(late, nil, Boundary{}, t0-h, t0, cfg); len(got) != 1 || got[0].Start != t0 {
		t.Errorf("edge after to = %v", got)
	}
	// a window ending more than grace_after before from is out
	early := []Row{{Start: t0 - h, End: t0 - 120_001, MaxOpen: h}}
	if got, _ := Compute(early, nil, Boundary{}, t0, t0+h, cfg); len(got) != 0 {
		t.Errorf("early window = %v", got)
	}
	if _, err := Compute(nil, nil, Boundary{}, 0, 1, Config{GraceAfter: -1}); err == nil {
		t.Error("negative grace accepted")
	}
}

// classify is M-02's rule as a fake (metrics.py@ad3758c:330-358): the
// counted part, the own part, and whether the outage is the box's.
func classify(o Span, w Spans) (counted, own int64, isOwn bool) {
	clamped := Span{max(o.Start, t0), min(o.End, t0+24*h)}
	counted = Length(Subtract(clamped, w))
	own = (clamped.End - clamped.Start) - counted
	isOwn = own > 0 && Contains(w, o.Start) && counted/1000 < 30
	return
}

// T-C07-31: the classification inputs (test_own_outages.py@ad3758c:50-96).
func TestT_C07_31_ClassificationInputs(t *testing.T) {
	w, _ := Compute([]Row{{Start: t0 + h, End: t0 + h + 60_000, MaxOpen: h}}, nil, Boundary{}, t0, t0+24*h, DefaultConfig())
	c, own, isOwn := classify(Span{t0 + h + 20_000, t0 + h + 620_000}, w)
	if c != 440_000 || own != 160_000 || isOwn {
		t.Errorf("10-min outage: counted %d own %d isOwn %v", c, own, isOwn)
	}
	if c, _, isOwn := classify(Span{t0 + h + 20_000, t0 + h + 140_000}, w); c != 0 || !isOwn {
		t.Errorf("inside window+grace: counted %d isOwn %v", c, isOwn)
	}
	if c, _, isOwn := classify(Span{t0 + 5*h, t0 + 5*h + 300_000}, w); c != 300_000 || isOwn {
		t.Errorf("isp outage: counted %d isOwn %v", c, isOwn)
	}
	// lost pings in a window: the minute starting at the window is covered
	if Length(Subtract(Span{t0 + h, t0 + h + 60_000}, w)) != 0 {
		t.Error("loss minute inside window counted")
	}
}

// T-C07-32: failover_rebuild (a reaction) never in Windows
// (test_review_fixes.py@ad3758c:128-135).
func TestT_C07_32_ReactionNotOwn(t *testing.T) {
	rows := []Row{{Start: t0 + h + 40_000, End: t0 + h + 70_000, MaxOpen: h, Reaction: true}}
	w, _ := Compute(rows, nil, Boundary{}, t0, t0+24*h, DefaultConfig())
	if len(w) != 0 {
		t.Fatalf("reaction in windows: %v", w)
	}
	if c, _, _ := classify(Span{t0 + h, t0 + h + 100_000}, w); c != 100_000 {
		t.Errorf("counted %d, want 100 s", c)
	}
}

// T-C07-33: spans are unclamped; Contains judges by the real start
// (test_review_fixes.py@ad3758c:137-146).
func TestT_C07_33_Unclamped(t *testing.T) {
	rows := []Row{{Start: t0 - 60_000, End: t0 + 60_000, MaxOpen: h}}
	w, _ := Compute(rows, nil, Boundary{}, t0, t0+24*h, DefaultConfig())
	if len(w) != 1 || w[0].Start != t0-65_000 {
		t.Fatalf("window clamped: %v", w)
	}
	if _, _, isOwn := classify(Span{t0 - 600_000, t0 + 200_000}, w); isOwn {
		t.Error("outage that began before the window judged own")
	}
}

// T-C07-34 (spans part): legacy stand-in only before the boundary
// (test_own_outages.py@ad3758c:78-90); the boundary itself is the reader's.
func TestT_C07_34_LegacyBoundary(t *testing.T) {
	ev := []int64{t0 + 2*h + 100_000}
	cfg := DefaultConfig()
	w, _ := Compute(nil, ev, Boundary{}, t0, t0+24*h, cfg)
	if !reflect.DeepEqual(w, Spans{{ev[0] - 180_000, ev[0] + 30_000}}) {
		t.Fatalf("no boundary: %v", w)
	}
	if _, _, isOwn := classify(Span{t0 + 2*h, t0 + 2*h + 90_000}, w); !isOwn {
		t.Error("legacy outage not own")
	}
	rows := []Row{{Start: t0 + 1000, End: t0 + 2000, MaxOpen: h}}
	w, _ = Compute(rows, ev, Boundary{TS: t0 + 1000, Known: true}, t0, t0+24*h, cfg)
	if len(w) != 1 || w[0].End != t0+2000+120_000 {
		t.Errorf("legacy after boundary counted: %v", w)
	}
	// the event exactly at the boundary does not stand in (ts < boundary)
	w, _ = Compute(nil, ev, Boundary{TS: ev[0], Known: true}, t0, t0+24*h, cfg)
	if len(w) != 0 {
		t.Errorf("event at boundary: %v", w)
	}
}
