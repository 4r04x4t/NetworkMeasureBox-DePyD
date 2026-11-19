package spans

import (
	"encoding/binary"
	"reflect"
	"testing"
)

// FuzzSpans: random windows → Compute sorted, non-overlapping, each span
// inside a source window plus grace, reactions absent, order independent.
func FuzzSpans(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}, int64(0), int64(1_000_000))
	f.Add(make([]byte, 64), int64(-5), int64(5))
	f.Fuzz(func(t *testing.T, data []byte, from, to int64) {
		rows, legacy := decode(data)
		cfg := DefaultConfig()
		got, err := Compute(rows, legacy, Boundary{TS: to / 2, Known: len(data)%2 == 0}, from, to, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range got {
			if s.End < s.Start || (i > 0 && s.Start <= got[i-1].End) {
				t.Fatalf("not sorted/disjoint: %v", got)
			}
			if !covered(s, rows, legacy, cfg) {
				t.Fatalf("span %v outside every source", s)
			}
		}
		rev := append([]Row(nil), rows...)
		for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
			rev[i], rev[j] = rev[j], rev[i]
		}
		again, _ := Compute(rev, legacy, Boundary{TS: to / 2, Known: len(data)%2 == 0}, from, to, cfg)
		if !reflect.DeepEqual(again, got) {
			t.Fatalf("order dependent: %v vs %v", got, again)
		}
		for _, r := range rows {
			if r.Reaction && Length(Subtract(Span{r.Start, r.End}, got)) == 0 && r.End > r.Start && !overlapOthers(r, rows, legacy, cfg) {
				t.Fatalf("reaction %v counted", r)
			}
		}
	})
}

// decode turns bytes into rows (17 bytes each) and legacy events.
func decode(b []byte) ([]Row, []int64) {
	var rows []Row
	var legacy []int64
	for len(b) >= 17 {
		start := int64(binary.BigEndian.Uint32(b[1:5]))*int64(b[5]) - int64(binary.BigEndian.Uint32(b[5:9]))<<20
		end := start + int64(binary.BigEndian.Uint32(b[9:13]))
		maxOpen := int64(binary.BigEndian.Uint32(b[13:17]))
		switch b[0] % 4 {
		case 0:
			rows = append(rows, Row{Start: start, End: end, MaxOpen: maxOpen})
		case 1:
			rows = append(rows, Row{Start: start, Open: true, MaxOpen: maxOpen})
		case 2:
			rows = append(rows, Row{Start: start, End: end, MaxOpen: maxOpen, Reaction: true})
		default:
			legacy = append(legacy, start)
		}
		b = b[17:]
	}
	return rows, legacy
}

// covered: s lies within the union of all candidate source spans.
func covered(s Span, rows []Row, legacy []int64, c Config) bool {
	return Length(Subtract(s, sources(rows, legacy, c))) == 0
}

func sources(rows []Row, legacy []int64, c Config) []Span {
	var src []Span
	for _, r := range rows {
		if r.Reaction {
			continue
		}
		end := r.End
		if r.Open {
			end = addSat(r.Start, r.MaxOpen)
		}
		src = append(src, Span{subSat(r.Start, c.GraceBefore), addSat(max(end, r.Start), c.GraceAfter)})
	}
	for _, ts := range legacy {
		src = append(src, Span{subSat(ts, c.LegacyBefore), addSat(ts, c.LegacyAfter)})
	}
	return src
}

// overlapOthers: a reaction span is also covered by own sources.
func overlapOthers(r Row, rows []Row, legacy []int64, c Config) bool {
	return Length(Subtract(Span{r.Start, r.End}, sources(rows, legacy, c))) == 0
}
