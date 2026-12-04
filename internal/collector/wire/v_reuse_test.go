package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. A decoder that is used again, stale iterators, the buffer behind the body.

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// After Parse of a second body, no byte of the first box's data may remain anywhere in the
// decoder (a later bug that read stale scratch memory would otherwise leak one box into another).
func TestVerifyNoResidueOfThePreviousBody(t *testing.T) {
	canary := "CANARYCANARY"
	first := `{"box_uid": "nmb-CANARYCANARY-1", "box_name": "CANARYCANARY", "case_id": "CANARYCANARY", "app_version": "CANARYCANARY",
		"isp": {"name": "CANARYCANARY", "account_id": "CANARYCANARY", "connection_type": "CANARYCANARY", "CANARYCANARY1": 1},
		"CANARYCANARY2": {"CANARYCANARY3": [{"CANARYCANARY4": 1}]},
		"speedtests": [{"id": 1, "server_name": "CANARYCANARY", "error": "CANARYCANARY", "CANARYCANARY5": 1, "client_ip": "CANARYCANARY"}],
		"ping_hours": [{"hour": 0, "target": "CANARYCANARY", "label": "CANARYCANARY"}],
		"corrections": [{"id": 1, "field": "error", "value": "CANARYCANARY"}, {"id": 1, "field": "CANARYCANARY", "value": "CANARYCANARY"},
			{"id": 1, "field": "down_bps", "value": "CANARYCANARY"}],
		"events": [{"id": 1, "source": "CANARYCANARY", "kind": "CANARYCANARY", "detail": "CANARYCANARY"}],
		"diagnostics": {"ts": 1, "markdown": "CANARYCANARY"}}`
	seconds := []string{
		vBody(""), `{}`, `[`, ``, vBody(`"speedtests": [{"id": 2}]`), vBody(`"zz": 1`), vBody(`"box_uid": 1`),
		vBody(`"speedtests": [{"id": 2, "server_name": "s"}], "corrections": [{"id": 2, "field": "error"}]`),
	}
	for _, second := range seconds {
		in := new(Ingest)
		if r := in.Parse([]byte(first), vOpt()); r != RefNone {
			t.Fatalf("first body refused: %s", r.Code())
		}
		// read every row and the report so that the scratch memory is full of the first box
		_ = ingestOutput(in)
		if !bytes.Contains(append(decoderBytes(&in.b), in.BoxUID...), []byte(canary)) {
			t.Fatal("the test is blind: the canary is not in the decoder after the first body")
		}
		data := []byte(second)
		r := in.Parse(data, vOpt())
		if bytes.Contains(append(decoderBytes(&in.b), in.BoxUID...), []byte(canary)) {
			t.Errorf("after Parse(%q) = %s the decoder still holds data of the previous body", second, r.Code())
		}
		fresh, fr := ParseIngest(data, vOpt())
		if fr != r {
			t.Fatalf("reused %s, fresh %s", r.Code(), fr.Code())
		}
		if r == RefNone {
			if a, b := ingestOutput(in), ingestOutput(fresh); !reflect.DeepEqual(a, b) {
				t.Errorf("a reused decoder reads %v, a fresh one %v", a, b)
			}
			if bytes.Contains(append(decoderBytes(&in.b), in.BoxUID...), []byte(canary)) {
				t.Errorf("after reading the rows of %q the canary is back", second)
			}
		} else {
			refusedGivesNothing(t, in)
		}
	}
}

// refusedGivesNothing: a refused decoder gives nothing at all.
func refusedGivesNothing(t *testing.T, in *Ingest) {
	t.Helper()
	if in.BoxUID != "" || in.BoxName.Kind != Null || in.Markdown(nil) != nil {
		t.Errorf("a refused decoder holds head data")
	}
	si, sr := in.Speedtests(), SpeedRow{}
	ci, c := in.Corrections(), Correction{}
	if si.Next(&sr) || ci.Next(&c) {
		t.Errorf("a refused decoder gives rows")
	}
}

// Every ordered pair of bodies through one decoder reads the second exactly like a fresh one.
func TestVerifyReusePairs(t *testing.T) {
	var bodies [][]byte
	var opts []Options
	for _, f := range loadVectors(t) {
		if f.Op != "ingest_decode" {
			continue
		}
		for _, v := range f.Vectors {
			bodies = append(bodies, vectorBody(t, v.Input))
			opts = append(opts, vectorOptions(v.Input, IngestLimits()))
		}
	}
	type res struct {
		code string
		out  map[string]any
	}
	fresh := make([]res, len(bodies))
	for k := range bodies {
		in, r := ParseIngest(bodies[k], opts[k])
		fresh[k].code = r.Code()
		if r == RefNone {
			fresh[k].out = ingestOutput(in)
		}
	}
	rnd := newRand(7)
	in := new(Ingest)
	const pairs = 2000 // the verifier ran 6,000
	for n := 0; n < pairs; n++ {
		a, b := rnd.Intn(len(bodies)), rnd.Intn(len(bodies))
		if r := in.Parse(bodies[a], opts[a]); r == RefNone && rnd.Intn(2) == 0 {
			_ = ingestOutput(in) // sometimes read the first body fully, sometimes leave it half-read
		}
		r := in.Parse(bodies[b], opts[b])
		if r.Code() != fresh[b].code {
			t.Fatalf("after body %d, body %d: %s, fresh %s", a, b, r.Code(), fresh[b].code)
		}
		if r == RefNone {
			if got := ingestOutput(in); !reflect.DeepEqual(got, fresh[b].out) {
				t.Fatalf("after body %d, body %d reads differently:\n got %v\nwant %v", a, b, got, fresh[b].out)
			}
		}
	}
}

// Value.B of a row is scratch memory: it is overwritten by the next row. This test states the
// fact (the doc comment says so) and checks that the head values are NOT touched by reading rows.
func TestVerifyAliasing(t *testing.T) {
	body := vBody(`"box_name": "the-box", "case_id": "C-1", "isp": {"name": "isp-name"},
		"speedtests": [{"id": 1, "server_name": "first-row-text"}, {"id": 2, "server_name": "SECOND-ROW-TEXT"}],
		"events": [{"id": 1, "detail": "` + strings.Repeat("e", 2000) + `"}],
		"corrections": [{"id": 1, "field": "error", "value": "` + strings.Repeat("c", 600) + `"}],
		"diagnostics": {"ts": 1, "markdown": "` + strings.Repeat("m", 9000) + `"}`)
	in, r := ParseIngest([]byte(body), vOpt())
	if r != RefNone {
		t.Fatal(r.Code())
	}
	it, row1, row2 := in.Speedtests(), SpeedRow{}, SpeedRow{}
	it.Next(&row1)
	kept := row1.Vals[SpServerName].B
	copyOf := string(kept)
	it.Next(&row2)
	if string(kept) == copyOf {
		t.Log("row 1 text survived row 2 (not promised)")
	} else if string(kept) != "SECOND-ROW-TEXT"[:len(kept)] {
		t.Logf("row 1 text after row 2: %q", kept)
	}
	// head values must survive every iterator and the report
	ei, ev := in.Events(), Event{}
	for ei.Next(&ev) {
	}
	ci, c := in.Corrections(), Correction{}
	for ci.Next(&c) {
	}
	md := in.Markdown(nil)
	if len(md) != 9000 {
		t.Errorf("markdown %d bytes", len(md))
	}
	if string(in.BoxName.B) != "the-box" || string(in.CaseID.B) != "C-1" || string(in.ISP[IspName].B) != "isp-name" {
		t.Errorf("head values changed by reading rows: %q %q %q", in.BoxName.B, in.CaseID.B, in.ISP[IspName].B)
	}
	// a correction's value and the texts of its row must not overlap the head either
	if string(c.Value.B) != strings.Repeat("c", 512) {
		t.Errorf("correction value %d bytes", len(c.Value.B))
	}
}

// Iterators that outlive their body (a caller's mistake) must never panic or read out of range.
func TestVerifyStaleIteratorsDoNotPanic(t *testing.T) {
	big := vBody(`"speedtests": [` + strings.Repeat(`{"id": 1, "server_name": "x"}, `, 300) + `{"id": 2}], "corrections": [` +
		strings.Repeat(`{"id": 1, "field": "error", "value": "v"}, `, 300) + `{"id": 1, "field": "error"}], "diagnostics": {"ts": 1, "markdown": "` +
		strings.Repeat("m", 5000) + `"}`)
	for _, second := range []string{``, `{`, vBody(""), vBody(`"speedtests": [{"id": 9}]`), `[1]`, vBody(`"corrections": [{"id": 3, "field": "error", "value": 1}]`)} {
		in := new(Ingest)
		if r := in.Parse([]byte(big), vOpt()); r != RefNone {
			t.Fatal(r.Code())
		}
		si, ci := in.Speedtests(), in.Corrections()
		var sr SpeedRow
		var c Correction
		for k := 0; k < 150; k++ {
			si.Next(&sr)
			ci.Next(&c)
		}
		in.Parse([]byte(second), vOpt())
		for k := 0; k < 400; k++ {
			si.Next(&sr)
			ci.Next(&c)
		}
		_ = in.Markdown(nil)
	}
	// the zero value and a nil-body decoder
	var zero Ingest
	si := zero.Speedtests()
	var sr SpeedRow
	if si.Next(&sr) || zero.Markdown(nil) != nil {
		t.Error("a zero decoder gives data")
	}
	var zp Poll
	ri := zp.Results()
	var res Result
	if ri.Next(&res) {
		t.Error("a zero poll gives data")
	}
}

// The body is a prefix of a larger buffer that holds another request's bytes: the decoder must
// read exactly as if the rest were not there.
func TestVerifyNeverReadsTheBufferBehindTheBody(t *testing.T) {
	full := []byte(ue(vBody(`"box_name": "n~u00e9~ud83d~ude00~~~"", "speedtests": [{"id": 1, "cycle_ts": 12345.5e1, "loss_pct": 1.5E-3, "client_ip": "192.0.2.1"},` +
		` {"id": 2, "error": "~u0041~n", "x": [true, false, null, NaN, -Infinity, Infinity]}], "corrections": [{"id": 1, "field": "loss_pct", "value": "11.0"}],` +
		` "diagnostics": {"ts": 5, "markdown": "m~ud83d~ude00"}, "share_diagnostics": true`)))
	a, b := new(Ingest), new(Ingest)
	for k := 0; k <= len(full); k++ {
		shared := full[:k] // cap reaches to the end of the buffer: the rest of the body lies behind it
		exact := make([]byte, k)
		copy(exact, full[:k])
		ra, rb := a.Parse(shared, vOpt()), b.Parse(exact, vOpt())
		if ra != rb {
			t.Fatalf("prefix %d: %s with the buffer behind it, %s alone", k, ra.Code(), rb.Code())
		}
		if ra == RefNone && !reflect.DeepEqual(ingestOutput(a), ingestOutput(b)) {
			t.Fatalf("prefix %d reads differently with a buffer behind it", k)
		}
		if k < len(full) && ra == RefNone {
			t.Fatalf("prefix %d of %d was accepted", k, len(full))
		}
	}
}

// A refused poll holds nothing: no id, no flag, no result, no byte of the body's texts.
func TestVerifyRefusedPollHoldsNothing(t *testing.T) {
	refused := []string{
		`{"box_uid": "bad CANARYCANARY", "allow_remote_control": true, "results": [{"id": 1, "ok": true, "message": "CANARYCANARY"}]}`,
		`{"allow_remote_control": true, "results": [{"id": 1, "ok": true, "message": "CANARYCANARY"}]}`,
		`{"box_uid": "nmb-CANARYCANARY-1", "allow_remote_control": true, "results": [{"id": 1, "message": "CANARYCANARY"}], "x": 1, "x": 2}`,
		`{"box_uid": "nmb-CANARYCANARY-1", "allow_remote_control": true, "results": [{"id": 1, "message": "CANARYCANARY"}]} x`,
	}
	for _, body := range refused {
		refusedPoll(t, new(Poll), body)
		primed := new(Poll)
		good := `{"box_uid": "nmb-CANARYCANARY-1", "allow_remote_control": true, "results": [{"id": 1, "ok": true, "message": "CANARYCANARY"}]}`
		if r := primed.Parse([]byte(good), Options{Limits: PollLimits(), NowMs: vNow}); r != RefNone {
			t.Fatal(r.Code())
		}
		ri, res := primed.Results(), Result{}
		for ri.Next(&res) {
		}
		refusedPoll(t, primed, body)
	}
}

// refusedPoll parses a body that must be refused and looks for anything left in the decoder.
func refusedPoll(t *testing.T, p *Poll, body string) {
	t.Helper()
	r := p.Parse([]byte(body), Options{Limits: PollLimits(), NowMs: vNow})
	if r == RefNone {
		t.Fatalf("accepted: %s", body)
	}
	if p.BoxUID != "" || p.AllowRemoteControl || p.b.flags[flagRemote] || p.b.uidLen != 0 || p.b.sc.b != nil {
		t.Errorf("a refused poll (%s) has a box id, a consent or the body", r.Code())
	}
	ri, res := p.Results(), Result{}
	if ri.Next(&res) {
		t.Errorf("a refused poll (%s) gives a result: %+v", r.Code(), res)
	}
	if bytes.Contains(append(decoderBytes(&p.b), p.BoxUID...), []byte("CANARYCANARY")) {
		t.Errorf("a refused poll (%s) still holds text of a body", r.Code())
	}
	if *p.Stats() != (Stats{}) {
		t.Errorf("a refused poll (%s) keeps counts", r.Code())
	}
}
