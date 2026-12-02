package wire

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// What the vectors cannot hold: bodies at the protocol's real sizes, and properties of the
// decoder as code (iterators, scratch memory, positions).

const (
	testUID = "nmb-abcd-efgh-jkmn"
	testNow = 1_800_000_000_000
)

func ingestOpts() Options { return Options{Limits: IngestLimits(), NowMs: testNow} }

func mustIngest(t testing.TB, body string) *Ingest {
	t.Helper()
	in, r := ParseIngest([]byte(body), ingestOpts())
	if r != RefNone {
		t.Fatalf("refused: %s", r.Code())
	}
	return in
}

// listBody is a body whose list name holds n copies of element.
func listBody(name, element string, n int) string {
	var sb strings.Builder
	sb.WriteString(`{"box_uid": "` + testUID + `", "` + name + `": [`)
	for k := 0; k < n; k++ {
		if k > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(element)
	}
	sb.WriteString("]}")
	return sb.String()
}

// T-COL-07: each list at its real limit is accepted, one element more refuses the whole body.
func TestListLimitsOfTheProtocol(t *testing.T) {
	cases := []struct {
		name, element string
		limit, kind   int
	}{
		{"speedtests", `{"id": 1}`, MaxSpeedtests, KindSpeed},
		{"ping_hours", `{"hour": 0, "target": "t"}`, MaxPingHours, KindPing},
		{"corrections", `{"id": 1, "field": "error", "value": null}`, MaxCorrections, KindCorrection},
		{"events", `{"id": 1}`, MaxEvents, KindEvent},
	}
	for _, c := range cases {
		in := mustIngest(t, listBody(c.name, c.element, c.limit))
		if got := in.Stats().Elements[c.kind]; got != c.limit {
			t.Errorf("%s: %d elements counted, want %d", c.name, got, c.limit)
		}
		if _, r := ParseIngest([]byte(listBody(c.name, c.element, c.limit+1)), ingestOpts()); r != RefTooManyRows {
			t.Errorf("%s with %d elements: %s, want too_many_rows", c.name, c.limit+1, r.Code())
		}
		if _, r := ParseIngest([]byte(listBody(c.name, "0", c.limit+1)), ingestOpts()); r != RefTooManyRows {
			t.Errorf("%s with %d skipped elements: %s, want too_many_rows", c.name, c.limit+1, r.Code())
		}
	}
	poll := func(n int) Refusal {
		body := strings.Replace(listBody("results", `{"id": 1, "ok": true}`, n), `"box_uid"`, `"allow_remote_control": true, "box_uid"`, 1)
		_, r := ParsePoll([]byte(body), Options{Limits: PollLimits(), NowMs: testNow})
		return r
	}
	if r := poll(MaxResults); r != RefNone {
		t.Errorf("results with %d entries: %s", MaxResults, r.Code())
	}
	if r := poll(MaxResults + 1); r != RefTooManyResults {
		t.Errorf("results with %d entries: %s, want too_many_results", MaxResults+1, r.Code())
	}
}

// T-COL-07, T-COL-11: the body limits of both routes at their real sizes.
func TestBodyLimitsOfTheProtocol(t *testing.T) {
	pad := func(n int) []byte {
		b := []byte(`{"box_uid": "` + testUID + `"}`)
		return append(b, bytes.Repeat([]byte{' '}, n-len(b))...)
	}
	if _, r := ParseIngest(pad(MaxIngestBody), ingestOpts()); r != RefNone {
		t.Errorf("ingest body of %d bytes: %s", MaxIngestBody, r.Code())
	}
	if _, r := ParseIngest(pad(MaxIngestBody+1), ingestOpts()); r != RefBodyTooLarge {
		t.Errorf("ingest body of %d bytes: %s", MaxIngestBody+1, r.Code())
	}
	if _, r := ParsePoll(pad(MaxPollBody), Options{Limits: PollLimits(), NowMs: testNow}); r != RefNone {
		t.Errorf("poll body of %d bytes: %s", MaxPollBody, r.Code())
	}
	if _, r := ParsePoll(pad(MaxPollBody+1), Options{Limits: PollLimits(), NowMs: testNow}); r != RefBodyTooLarge {
		t.Errorf("poll body of %d bytes: %s", MaxPollBody+1, r.Code())
	}
	if _, r := ParseIngest(nil, ingestOpts()); r != RefEmptyBody {
		t.Errorf("nil body: %s", r.Code())
	}
	if _, r := ParseIngest(pad(40), Options{NowMs: testNow}); r != RefBodyTooLarge {
		t.Errorf("Options without limits must refuse everything: %s", r.Code())
	}
}

// T-COL-02: the report is cut to MaxMarkdown bytes at a UTF-8 boundary, and Markdown allocates
// no more than the text needs.
func TestMarkdownCut(t *testing.T) {
	text := strings.Repeat("a", MaxMarkdown-1) + "é" + "tail"
	in := mustIngest(t, `{"box_uid": "`+testUID+`", "diagnostics": {"ts": 5, "markdown": "`+text+`"}}`)
	md := in.Markdown(nil)
	if len(md) != MaxMarkdown-1 || md[len(md)-1] != 'a' {
		t.Fatalf("report cut to %d bytes, want %d (the two-byte letter must not be split)", len(md), MaxMarkdown-1)
	}
	if cap(md) > MaxMarkdown {
		t.Errorf("Markdown allocated %d bytes", cap(md))
	}
	exact := strings.Repeat("é", MaxMarkdown/2)
	in = mustIngest(t, `{"box_uid": "`+testUID+`", "diagnostics": {"ts": 5, "markdown": "`+exact+`"}}`)
	if md = in.Markdown(nil); string(md) != exact {
		t.Fatalf("a report of exactly %d bytes came back with %d", MaxMarkdown, len(md))
	}
}

// Markdown appends to the buffer it is given; without one it allocates once, also for a text
// whose every byte grows to U+FFFD; and a decoder that read nothing gives nothing.
func TestMarkdownBuffer(t *testing.T) {
	small := mustIngest(t, `{"box_uid": "`+testUID+`", "diagnostics": {"ts": 5, "markdown": "abc"}}`)
	md := small.Markdown(nil)
	if string(md) != "abc" || cap(md) > 32 {
		t.Errorf("small report: %q in %d bytes", md, cap(md))
	}
	grows := mustIngest(t, "{\"box_uid\": \""+testUID+"\", \"diagnostics\": {\"ts\": 5, \"markdown\": \""+strings.Repeat("\x7f\xff", 500)+"\"}}")
	md = grows.Markdown(nil)
	if first := grows.Markdown(md[:0]); string(md) != strings.Repeat("\ufffd", 1000) || &first[0] != &md[0] || cap(md) > 3200 {
		t.Errorf("a report of bytes that each become U+FFFD: %d bytes kept in a buffer of %d", len(md), cap(md))
	}
	var zero Ingest
	var row SpeedRow
	if it := zero.Speedtests(); it.Next(&row) || zero.Markdown(nil) != nil {
		t.Error("an Ingest that read no body gave a row or a report")
	}
	dst := make([]byte, 0, 16)
	if md = small.Markdown(dst); string(md) != "abc" || &md[0] != &dst[:1][0] {
		t.Error("Markdown must append to the buffer it is given")
	}
	if none := mustIngest(t, `{"box_uid": "`+testUID+`"}`); none.Markdown(nil) != nil || none.Diagnostics != DiagAbsent {
		t.Error("a body without diagnostics has no report text")
	}
}

// fullRow is a speed row with every text member at its limit and every other member set.
func fullRow(id int) string {
	long := strings.Repeat("x", 600)
	return fmt.Sprintf(`{"id": %d, "ts": 5, "trigger": "manual", "status": "ok", "engine": "librespeed", "server_id": 1, `+
		`"server_name": %q, "server_host": %q, "server_location": %q, "down_bps": 1, "up_bps": 2, "ping_us": 3, "jitter_us": 4, `+
		`"loss_pct": 0.5, "down_loaded_lat_ms": 1.5, "up_loaded_lat_ms": 2.5, "bufferbloat_grade": %q, "connection_type": %q, `+
		`"client_ip": "2001:db8:1111:2222:3333:4444:5555:6666", "client_ipv6": "2001:db8:1111:2222:3333:4444:5555:6666", `+
		`"result_url": %q, "error": %q, "bound_iface": %q, "cycle_ts": 4, "duration_ms": 9, "nmb_version": %q, "box_mode": "standalone", `+
		`"client_ip_source": "engine", "server_ip": "2001:db8:1111:2222:3333:4444:5555:6666", "uplink_kind": "passthrough", `+
		`"isp_path": "behind_router", "setup_source": "recorded"}`, id, long, long, long, long, long, long, long, long, long)
}

// The scratch memory of one row is large enough for the largest row: no text of a row ever
// moves to a second, growing buffer (bound.memory).
func TestScratchHoldsTheLargestRow(t *testing.T) {
	in := mustIngest(t, `{"box_uid": "`+testUID+`", "speedtests": [`+fullRow(1)+`, `+fullRow(2)+`]}`)
	it, row, n := in.Speedtests(), SpeedRow{}, 0
	for it.Next(&row) {
		n++
		if len(in.b.buf) > scratchBytes || &in.b.buf[:1][0] != &in.b.room[0] {
			t.Fatalf("row %d: the row's texts left the fixed scratch memory (%d bytes)", n, len(in.b.buf))
		}
		checkFullRow(t, &row)
	}
	if n != 2 {
		t.Fatalf("%d rows", n)
	}
}

func checkFullRow(t *testing.T, row *SpeedRow) {
	t.Helper()
	for k, v := range row.Vals {
		if v.Kind == Null {
			t.Errorf("member %s is NULL", SpeedFieldName(k))
		}
		if v.Kind == Text && (len(v.B) > 512 || !utf8.Valid(v.B)) {
			t.Errorf("member %s has %d bytes", SpeedFieldName(k), len(v.B))
		}
	}
	if string(row.Vals[SpClientIP].B) != "2001:db8:1111:2222:3333:4444:5555:6666" || len(row.Vals[SpError].B) != 512 {
		t.Errorf("values wrong: %q, %d bytes of error", row.Vals[SpClientIP].B, len(row.Vals[SpError].B))
	}
}

// scratchNeed is the most scratch memory the texts of one row of a table can take.
func scratchNeed(tab []field) int {
	sum := 0
	for _, f := range tab {
		switch f.typ {
		case tText:
			sum += f.limit
		case tCode:
			sum += maxCodeBytes
		case tIP:
			sum += maxIPBytes
		}
	}
	return sum
}

// The two fixed buffers are as large as the tables can ask for: a row's texts, plus a
// correction's value, which is read into the same scratch; and the body's own texts.
func TestScratchSizes(t *testing.T) {
	for kind := 0; kind < NumKinds; kind++ {
		if need := scratchNeed(rowFields(kind)) + maxNumberBytes + 1 + 512; need > scratchBytes {
			t.Errorf("kind %d: a row needs %d bytes of scratch, the buffer has %d", kind, need, scratchBytes)
		}
	}
	if need := scratchNeed(ingestFields) + scratchNeed(ispFields); need > headBytes {
		t.Errorf("the body's own texts need %d bytes, the buffer has %d", need, headBytes)
	}
}

// Iterators of one body may be used in any order and more than once; each gives the stored rows
// of its list, and the counts of the validating pass do not change (pass.two).
func TestIteratorsAreIndependent(t *testing.T) {
	in := mustIngest(t, iteratorBody)
	s1, s2, ev := in.Speedtests(), in.Speedtests(), in.Events()
	var a, b SpeedRow
	var e Event
	var seq []string
	for s1.Next(&a) {
		seq = append(seq, "s"+strconv.FormatInt(a.Vals[SpID].I, 10)+string(a.Vals[SpError].B))
		if ev.Next(&e) {
			seq = append(seq, "e"+strconv.FormatInt(e.Vals[EvID].I, 10)+string(e.Vals[EvDetail].B))
		}
		if s2.Next(&b) {
			seq = append(seq, "t"+strconv.FormatInt(b.Vals[SpID].I, 10)+string(b.Vals[SpError].B))
		}
	}
	if got, want := strings.Join(seq, " "), "s1a e10x t1a s2b e11y t2b s3c t3c"; got != want {
		t.Errorf("interleaved iterators gave %q, want %q", got, want)
	}
	again := s1.Next(&a)
	if again || s1.Next(&a) || ev.Next(&e) {
		t.Error("an iterator at its end gave a row")
	}
}

const iteratorBody = `{"box_uid": "` + testUID + `", "speedtests": [{"id": 1, "error": "a"}, 7, {"id": 2, "error": "b"}, {"ts": 1}, {"id": 3, "error": "c"}],
 "events": [{"id": 10, "detail": "x"}, {"id": 11, "detail": "y"}], "ping_hours": [{"hour": 0, "target": "t"}],
 "corrections": [{"id": 1, "field": "error", "value": "new"}, {"id": 1, "field": "ts", "value": 1}]}`

// Reading rows does not change the counts of the validating pass, and a correction comes out
// with the index of its member.
func TestReadingRowsKeepsTheCounts(t *testing.T) {
	in := mustIngest(t, iteratorBody)
	before := *in.Stats()
	ci, c, n := in.Corrections(), Correction{}, 0
	for ci.Next(&c) {
		n++
		if c.ID != 1 || c.Field != SpError || string(c.Value.B) != "new" {
			t.Errorf("correction %+v", c)
		}
	}
	if n != 1 {
		t.Errorf("%d corrections to apply, want 1", n)
	}
	checkIngest(t, in)
	if *in.Stats() != before {
		t.Error("reading rows changed the counts of the validating pass")
	}
	if st := in.Stats(); st.Elements[KindSpeed] != 5 || st.Skipped[KindSpeed] != 2 || st.Skipped[KindCorrection] != 1 {
		t.Errorf("counts: %+v", st)
	}
}

// The decoder reads only the bytes it is given: bytes behind the slice that would complete or
// change the body are never seen.
func TestNeverReadsPastTheBody(t *testing.T) {
	u, pair := "\\u00e9", "\\ud83d\\ude00"
	for _, tail := range []string{
		`"speedtests": [{"id": 1, "error": "abc"}]}`,
		`"box_name": "` + u + `"}`, `"box_name": "x` + pair + `"}`, `"box_name": "\\ud83d"}`, `"` + u + `": "\\n"}`,
		`"diagnostics": {"ts": 5, "markdown": "` + pair + u + `"}}`, `"corrections": [{"id": 1, "field": "error", "value": "` + u + `"}]}`,
		`"speedtests": [{"id": 1e2, "loss_pct": 1.5e-1}]}`, `"later": [NaN, -Infinity, true, null]}`,
	} {
		whole := []byte(`{"box_uid": "` + testUID + `", ` + tail + `  `)
		for n := 0; n < len(whole); n++ {
			exact := append([]byte(nil), whole[:n]...)
			_, want := ParseIngest(exact, ingestOpts())
			_, got := ParseIngest(whole[:n], ingestOpts())
			if got != want {
				t.Fatalf("%s cut at %d: %s with spare bytes behind the slice, %s without", tail, n, got.Code(), want.Code())
			}
			if n < len(whole)-2 && want == RefNone {
				t.Fatalf("%s: a body cut at %d was accepted", tail, n)
			}
		}
	}
}

// T-COL-08: every prefix and every single-byte change of a real body is answered with a refusal
// from the fixed list or decoded; nothing panics (T-COL-09 at decode level).
func TestEveryPrefixAndByteFlip(t *testing.T) {
	flips := [][]byte{{'"', 0}, {'\\', 0xff}, {'{', 'N'}, {'[', ','}}
	in := new(Ingest)
	for _, f := range loadVectors(t) {
		if f.Op != "ingest_decode" {
			continue
		}
		for _, v := range f.Vectors {
			body := vectorBody(t, v.Input)
			if len(body) <= 400 {
				prefixesAndFlips(t, in, body, flips)
			}
		}
	}
}

func prefixesAndFlips(t *testing.T, in *Ingest, body []byte, flips [][]byte) {
	for n := 0; n <= len(body); n++ {
		decodeInto(t, in, body[:n])
	}
	mut := append([]byte(nil), body...)
	for n := range body {
		for _, c := range flips[n%len(flips)] {
			mut[n] = c
			decodeInto(t, in, mut)
		}
		mut[n] = body[n]
	}
}

// Ingest.Parse and Poll.Parse clear everything of the body read before: a decoder that is used
// again gives exactly what a new one gives, and after a refusal it holds nothing.
func TestParseAgainClearsEverything(t *testing.T) {
	plain := `{"box_uid": "` + testUID + `"}`
	in := new(Ingest)
	if r := in.Parse([]byte(richBody), ingestOpts()); r != RefNone {
		t.Fatal(r.Code())
	}
	if r := in.Parse([]byte(plain), ingestOpts()); r != RefNone {
		t.Fatal(r.Code())
	}
	fresh := mustIngest(t, plain)
	if got, want := ingestOutput(in), ingestOutput(fresh); !reflect.DeepEqual(got, want) || len(got) != 1 {
		t.Errorf("a decoder used again gives %v, a new one %v", got, want)
	}
	if *in.Stats() != (Stats{}) || in.Markdown(nil) != nil {
		t.Error("counts or report of the body read before are still there")
	}
}

const richBody = `{"box_uid": "nmb-rich-rich-rich", "box_name": "rich", "isp": {"name": "isp"}, "share_diagnostics": true,
 "allow_remote_control": true, "speedtests": [{"id": 1, "error": "e", "ts": "x"}, 5], "events": [{"id": 2}],
 "corrections": [{"id": 1, "field": "error", "value": "v"}], "diagnostics": {"ts": 5, "markdown": "report"}, "sent_at": true}`

// After a refusal a decoder that is used again holds nothing of the body read before it.
func TestRefusalClearsEverything(t *testing.T) {
	in := new(Ingest)
	if r := in.Parse([]byte(richBody), ingestOpts()); r != RefNone {
		t.Fatal(r.Code())
	}
	if r := in.Parse([]byte(`{"box_uid": "x"}`), ingestOpts()); r != RefBoxUID {
		t.Fatal(r.Code())
	}
	var row SpeedRow
	it := in.Speedtests()
	if it.Next(&row) || in.BoxUID != "" || in.ShareDiagnostics || in.BoxName.Kind != Null || in.b.sc.b != nil {
		t.Error("a refused body left values of the body read before in the decoder")
	}
}

func TestPollParseAgainClearsEverything(t *testing.T) {
	plain := `{"box_uid": "` + testUID + `"}`
	p := new(Poll)
	opt := Options{Limits: PollLimits(), NowMs: testNow}
	if r := p.Parse([]byte(`{"box_uid": "nmb-rich-rich-rich", "allow_remote_control": true, "results": [{"id": 1}]}`), opt); r != RefNone {
		t.Fatal(r.Code())
	}
	if r := p.Parse([]byte(plain), opt); r != RefNone || p.BoxUID != testUID || p.AllowRemoteControl || p.Stats().Elements[KindResult] != 0 {
		t.Errorf("a poll decoder used again: %s %+v", r.Code(), p.BoxUID)
	}
	var res Result
	if ri := p.Results(); ri.Next(&res) {
		t.Error("a result of the poll read before came back")
	}
	if r := p.Parse([]byte(`[]`), opt); r != RefNotObject || p.BoxUID != "" {
		t.Errorf("refused poll: %s %q", r.Code(), p.BoxUID)
	}
}
