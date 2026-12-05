package wire

import (
	"strings"
	"testing"
)

// Complete tells the server that an iterator walked its whole list: false before the end, true
// at the end, and false for good when the walk stopped early because the body or the decoder
// was changed under it.

const completeBody = `{"box_uid": "` + testUID + `", "speedtests": [{"id": 1}, 7, {"id": 2}, {"ts": 5}, {"id": 3}],
 "ping_hours": [{"hour": 0, "target": "t"}], "events": [], "corrections": [{"id": 1, "field": "error"}, {"id": 1, "field": "ts"}]}`

func TestCompleteAfterAWholeWalk(t *testing.T) {
	in := mustIngest(t, completeBody)
	si, sr, n := in.Speedtests(), SpeedRow{}, 0
	if si.Complete() {
		t.Error("complete before the first row")
	}
	for si.Next(&sr) {
		n++
		if si.Complete() {
			t.Errorf("complete after row %d of 3", n)
		}
	}
	if n != 3 || !si.Complete() || si.Next(&sr) || !si.Complete() {
		t.Errorf("%d rows read, complete %v", n, si.Complete())
	}
}

func TestCompleteOnEveryList(t *testing.T) {
	in := mustIngest(t, completeBody)
	var sr SpeedRow
	pi, pr := in.PingHours(), PingHour{}
	ei, er := in.Events(), Event{}
	ci, c := in.Corrections(), Correction{}
	for pi.Next(&pr) {
	}
	for ei.Next(&er) {
	}
	for ci.Next(&c) {
	}
	if !pi.Complete() || !ei.Complete() || !ci.Complete() {
		t.Errorf("after whole walks: ping %v, events %v (an empty list), corrections %v", pi.Complete(), ei.Complete(), ci.Complete())
	}
	none := mustIngest(t, `{"box_uid": "`+testUID+`"}`)
	absent := none.Speedtests()
	if absent.Next(&sr) || !absent.Complete() {
		t.Error("a list the body does not have is walked whole at once")
	}
}

// walk reads an iterator to its end and returns how many rows it gave.
func walk(si *SpeedIter) int {
	n, sr := 0, SpeedRow{}
	for si.Next(&sr) {
		n++
	}
	return n
}

// The caller's mistake: the body changes while it is read. However the walk ends then, it is
// not a whole walk.
func TestCompleteIsFalseAfterAnEarlyEnd(t *testing.T) {
	const list = `[{"id": 1}, {"id": 2}, {"id": 3}]`
	body := `{"box_uid": "` + testUID + `", "speedtests": ` + list + `}`
	at := strings.Index(body, list)
	for _, c := range []struct {
		what   string
		offset int
		with   byte
		rows   int
	}{
		{"a row broken", strings.Index(list, `{"id": 2}`), '!', 1},
		{"the comma after the first row became the end of the list", strings.Index(list, `, {"id": 2}`), ']', 1},
		{"the comma after the second row broken", strings.Index(list, `, {"id": 3}`), '!', 2},
		{"the closing bracket broken, after every element was passed", len(list) - 1, '!', 3},
	} {
		data := []byte(body)
		in := new(Ingest)
		if r := in.Parse(data, ingestOpts()); r != RefNone {
			t.Fatal(r.Code())
		}
		si := in.Speedtests()
		data[at+c.offset] = c.with
		if n := walk(&si); n != c.rows || si.Complete() {
			t.Errorf("%s: %d rows read (want %d), complete %v (want false)", c.what, n, c.rows, si.Complete())
		}
	}
}

// An iterator belongs to the body it was made for: once the decoder is given another body (the
// same bytes again included) it gives no row and never says it walked a whole list.
func TestIteratorOfAnEarlierBody(t *testing.T) {
	data := []byte(completeBody)
	in := new(Ingest)
	if r := in.Parse(data, ingestOpts()); r != RefNone {
		t.Fatal(r.Code())
	}
	var sr SpeedRow
	started, fresh, events := in.Speedtests(), in.Speedtests(), in.Events()
	started.Next(&sr)
	var er Event
	if events.Next(&er) || !events.Complete() {
		t.Fatal("the empty list must be walked whole at once")
	}
	if r := in.Parse(data, ingestOpts()); r != RefNone {
		t.Fatal(r.Code())
	}
	if n := walk(&started); n != 0 || started.Complete() {
		t.Errorf("an iterator that had started gave %d rows of the next body, complete %v", n, started.Complete())
	}
	if n := walk(&fresh); n != 0 || fresh.Complete() {
		t.Errorf("an iterator that had not started gave %d rows of the next body, complete %v", n, fresh.Complete())
	}
	if events.Complete() {
		t.Error("an iterator that had walked its list whole still says so for the next body")
	}
	now := in.Speedtests()
	if n := walk(&now); n != 3 || !now.Complete() {
		t.Errorf("the iterator of the body itself: %d rows, complete %v", n, now.Complete())
	}
}

func TestPollIteratorOfAnEarlierBody(t *testing.T) {
	data := []byte(`{"box_uid": "` + testUID + `", "results": [{"id": 1}, {"id": 2}]}`)
	opt := Options{Limits: PollLimits(), NowMs: testNow}
	p := new(Poll)
	if r := p.Parse(data, opt); r != RefNone {
		t.Fatal(r.Code())
	}
	old, res := p.Results(), Result{}
	if r := p.Parse(data, opt); r != RefNone {
		t.Fatal(r.Code())
	}
	if old.Next(&res) || old.Complete() {
		t.Error("an iterator of the poll read before gives a result of the next one, or says it walked it")
	}
	if r := p.Parse([]byte(`[]`), opt); r != RefNotObject {
		t.Fatal(r.Code())
	}
	after := p.Results()
	if r := p.Parse(data, opt); r != RefNone {
		t.Fatal(r.Code())
	}
	if after.Next(&res) || after.Complete() {
		t.Error("an iterator made after a refusal gives a result of the next body")
	}
}

func TestCompleteOnPoll(t *testing.T) {
	p, r := ParsePoll([]byte(`{"box_uid": "`+testUID+`", "results": [{"id": 1}, {}, {"id": 2}]}`), Options{Limits: PollLimits(), NowMs: testNow})
	if r != RefNone {
		t.Fatal(r.Code())
	}
	ri, res, n := p.Results(), Result{}, 0
	for ri.Next(&res) {
		n++
	}
	if n != 2 || !ri.Complete() {
		t.Errorf("%d results, complete %v", n, ri.Complete())
	}
	var zero Poll
	zi := zero.Results()
	if zi.Next(&res) || !zi.Complete() {
		t.Error("a poll decoder that read nothing: nothing to walk, so the walk is whole")
	}
}

// V-07: a number is whole when no digit other than 0 stands behind the moved decimal point.
func TestIsWhole(t *testing.T) {
	whole := []string{"1", "1.0", "1e0", "10e-1", "0", "-0.0", "0.000e5", "100e-2", "1.000000000000000000000000000000000000", "0.1e1", "12345e3", "0e-99999"}
	not := []string{"1.9", "1.0000000000000000000000001", "0.9999", "10e-2", "1e-1", "0.1", "5e-324", "1.5e0", "15e-1", "0.000000001e8", "1e-999999999"}
	for _, s := range whole {
		if !isWhole([]byte(s)) {
			t.Errorf("isWhole(%q) is false", s)
		}
	}
	for _, s := range not {
		if isWhole([]byte(s)) {
			t.Errorf("isWhole(%q) is true", s)
		}
	}
}
