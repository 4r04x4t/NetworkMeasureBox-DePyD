package wire

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// What must hold for every body the decoder accepts, whatever it held: used by the unit tests
// and by the fuzz targets.

// decodeAll parses a body and reads everything it holds, checking what must hold for any input.
func decodeAll(t testing.TB, data []byte) (*Ingest, Refusal) {
	t.Helper()
	in := new(Ingest)
	if r := decodeInto(t, in, data); r != RefNone {
		return nil, r
	}
	return in, RefNone
}

// decodeInto is decodeAll with a decoder that is used again.
func decodeInto(t testing.TB, in *Ingest, data []byte) Refusal {
	t.Helper()
	r := in.Parse(data, ingestOpts())
	if r != RefNone {
		if r > RefBoxUID || in.BoxUID != "" || in.b.sc.b != nil {
			t.Fatalf("refusal %d is not a decoder's, or the decoder kept something of the body", r)
		}
		return r
	}
	checkIngest(t, in)
	if work := in.b.sc.work; work > workPerByte*int64(len(data))+workFixed {
		t.Fatalf("work %d for a body of %d bytes is over the bound", work, len(data))
	}
	return r
}

// checkIngest reads every list and checks the invariants of a decoded body.
func checkIngest(t testing.TB, in *Ingest) {
	t.Helper()
	st := in.Stats()
	if !BoxUIDValid([]byte(in.BoxUID)) {
		t.Fatalf("accepted box_uid %q", in.BoxUID)
	}
	checkValues(t, ingestFields[:inSentAt+1], []Value{{}, {}, in.BoxName, in.CaseID, in.AppVersion, in.SentAt})
	checkValues(t, ispFields, in.ISP[:])
	counts := [NumKinds]int{
		KindSpeed: checkSpeedRows(t, in), KindPing: checkPingHours(t, in),
		KindCorrection: checkCorrections(t, in), KindEvent: checkEvents(t, in),
	}
	for kind, n := range counts {
		if n != st.Elements[kind]-st.Skipped[kind] || st.Elements[kind] > in.b.opt.Limits.Rows[kind] {
			t.Fatalf("kind %d: %d rows read, %d elements, %d skipped", kind, n, st.Elements[kind], st.Skipped[kind])
		}
	}
	md := in.Markdown(nil)
	noText := in.Diagnostics == DiagAbsent || in.Diagnostics == DiagNoText
	if len(md) > MaxMarkdown || !utf8.Valid(md) || (md == nil) != noText || strings.ContainsFunc(string(md), isControl) {
		t.Fatalf("report text of %d bytes in state %d", len(md), in.Diagnostics)
	}
}

func checkSpeedRows(t testing.TB, in *Ingest) int {
	t.Helper()
	n, si, sr := 0, in.Speedtests(), SpeedRow{}
	for si.Next(&sr) {
		n++
		checkValues(t, speedFields, sr.Vals[:])
		if sr.Vals[SpID].Kind != Int || (sr.Vals[SpTS].Kind == Int && sr.Vals[SpTS].I > in.b.opt.NowMs+FutureMs) {
			t.Fatalf("speed row without an id or with a future time: %+v", sr.Vals[:2])
		}
	}
	return n
}

func checkEvents(t testing.TB, in *Ingest) int {
	t.Helper()
	n, ei, er := 0, in.Events(), Event{}
	for ei.Next(&er) {
		n++
		checkValues(t, eventFields, er.Vals[:])
		if er.Vals[EvID].Kind != Int || (er.Vals[EvTS].Kind == Int && er.Vals[EvTS].I > in.b.opt.NowMs+FutureMs) {
			t.Fatalf("event without an id or with a future time: %+v", er.Vals[:2])
		}
	}
	return n
}

func checkCorrections(t testing.TB, in *Ingest) int {
	t.Helper()
	n, ci, c := 0, in.Corrections(), Correction{}
	for ci.Next(&c) {
		n++
		if c.Field <= SpTS || c.Field >= NumSpeedFields || c.ID < 1 || c.ID > maxID {
			t.Fatalf("correction %+v", c)
		}
		one := [1]Value{c.Value}
		checkValues(t, speedFields[c.Field:c.Field+1], one[:])
	}
	return n
}

func checkPingHours(t testing.TB, in *Ingest) int {
	t.Helper()
	n, pi, pr := 0, in.PingHours(), PingHour{}
	for pi.Next(&pr) {
		n++
		checkValues(t, pingFields, pr.Vals[:])
		h := pr.Vals[PhHour]
		if h.Kind != Int || h.I%hourMs != 0 || h.I > in.b.opt.NowMs+FutureMs || len(pr.Vals[PhTarget].B) == 0 {
			t.Fatalf("ping hour %+v", pr.Vals[:2])
		}
		if s, l := pr.Vals[PhSent], pr.Vals[PhLost]; s.Kind == Int && l.Kind == Int && l.I > s.I {
			t.Fatalf("more lost than sent: %d > %d", l.I, s.I)
		}
	}
	return n
}

// checkValues: every decoded value fits its member's type, range, limit or list.
func checkValues(t testing.TB, tab []field, vals []Value) {
	t.Helper()
	for k, v := range vals {
		if !valueFits(&tab[k], v) {
			t.Fatalf("member %s holds %+v", tab[k].name, v)
		}
	}
}

func valueFits(f *field, v Value) bool {
	switch v.Kind {
	case Null:
		return true
	case Int:
		return (f.typ == tInt && v.I >= f.min && v.I <= f.max) || (f.typ == tBool && (v.I == 0 || v.I == 1))
	case Real:
		return f.typ == tReal && v.F >= 0 && v.F <= f.fmax && (v.F != 0 || 1/v.F > 0)
	case Text:
		return utf8.Valid(v.B) && textFits(f, v.B)
	}
	return false
}

func textFits(f *field, b []byte) bool {
	for _, r := range string(b) {
		if isControl(r) {
			return false
		}
	}
	switch f.typ {
	case tText:
		return len(b) <= f.limit
	case tCode:
		return codeKnown(f.codes, b)
	case tIP:
		return len(b) <= 45
	}
	return false
}
