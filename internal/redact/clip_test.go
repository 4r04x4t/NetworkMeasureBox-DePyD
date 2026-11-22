package redact

import "testing"

// clipped's contract (sixth check, m2): the spans of a region that scanAfter reads are cut to
// its new text. A span inside the output already written is gone (cut to the region's start it
// would end before it begins); one that begins in it begins at the region's start, under the
// marker the output ends in; the rest of a cut MAC address is no address (its pseudonym would
// number the whole address and be written for a part of it). In whole runs no output depends
// on the first and the last (20,000 long inputs, the same output with either removed): a region
// read with its input as context masks every MAC that crosses its start, and emit and settle
// pass over a span that ends before the region; so the contract is held here.
func TestClippedSpans(t *testing.T) {
	e := &stream{clip: 10}
	got := e.clipped([]span{
		{start: 2, end: 8, kind: KindSecret},
		{start: 4, end: 14, kind: KindMAC, rep: repMAC, mac: 7},
		{start: 12, end: 16, kind: KindSecret},
	})
	if len(got) != 2 {
		t.Fatalf("got %d spans, want 2: %+v", len(got), got)
	}
	if a := got[0]; a.start != 10 || a.end != 14 || !a.under || a.rep != repMarker || a.kind != KindSecret {
		t.Errorf("the cut address: %+v", a)
	}
	if b := got[1]; b.start != 12 || b.end != 16 || b.under {
		t.Errorf("the span after the cut: %+v", b)
	}
	if e := (&stream{}); len(e.clipped([]span{{start: 2, end: 8}})) != 1 {
		t.Error("without a cut nothing is cut")
	}
}
