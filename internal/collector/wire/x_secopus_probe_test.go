package wire

// Probes of the independent security verifier (verify/S-13a-security-opus). They print what the
// decoder does; the assertions are the verifier's expectations.

import (
	"math"
	"strings"
	"testing"
)

func xCorr(t *testing.T, opt Options, value string, field string) (n int, c Correction, stats *Stats) {
	t.Helper()
	body := `{"protocol":1,"box_uid":"` + vUID + `","corrections":[{"id":5,"field":"` + field + `","value":` + value + `}]}`
	in, r := ParseIngest([]byte(body), opt)
	if r != RefNone {
		t.Fatalf("refused %v", r.Code())
	}
	it := in.Corrections()
	for it.Next(&c) {
		n++
	}
	if !it.Complete() {
		t.Fatalf("not complete")
	}
	return n, c, in.Stats()
}

func TestXCorrectionFutureTime(t *testing.T) {
	far := `9000000000000` // year 2255, far beyond now+24h
	n, c, _ := xCorr(t, vOpt(), far, "cycle_ts")
	t.Logf("cycle_ts future: kept=%d kind=%v I=%d", n, c.Value.Kind, c.Value.I)
	// Consistent with an upload: only speed ts is distrusted (rule row.speed), cycle_ts is not.
	if n != 1 {
		t.Errorf("cycle_ts correction left out")
	}
}

func TestXCorrectionKinds(t *testing.T) {
	for _, tc := range []struct{ v, f string }{
		{`1.5`, "down_bps"}, {`-1`, "down_bps"}, {`"-1"`, "down_bps"}, {`"1e400"`, "loss_pct"},
		{`1e400`, "loss_pct"}, {`"x"`, "box_mode"}, {`"` + strings.Repeat("a", 600) + `"`, "error"},
		{`"0x10"`, "down_bps"}, {`" 1"`, "down_bps"}, {`"1 "`, "down_bps"}, {`"١"`, "down_bps"},
		{`"1\u0000"`, "down_bps"}, {`"1"`, "down_bps"}, {`12345678901234567890123456789012345678901`, "down_bps"},
		{`-0`, "loss_pct"}, {`"-0.0"`, "loss_pct"}, {`"NaN"`, "loss_pct"}, {`"Infinity"`, "loss_pct"},
	} {
		n, c, _ := xCorr(t, vOpt(), tc.v, tc.f)
		vb := string(c.Value.B)
		if len(vb) > 20 {
			vb = vb[:20] + "..."
		}
		t.Logf("%-12s %-30.30s kept=%d kind=%v I=%d F=%v B=%q", tc.f, tc.v, n, c.Value.Kind, c.Value.I, c.Value.F, vb)
		if c.Value.Kind == Real && (math.IsNaN(c.Value.F) || math.IsInf(c.Value.F, 0) || math.Signbit(c.Value.F)) {
			t.Errorf("non-finite or negative zero real kept: %v", c.Value.F)
		}
	}
}

func TestXLimitsHostile(t *testing.T) {
	body := []byte(`{"box_uid":"` + vUID + `","speedtests":[]}`)
	for _, l := range []Limits{{Body: -1}, {Body: math.MaxInt, Rows: [NumKinds]int{-1, -1, -1, -1, -1}}} {
		_, r := ParseIngest(body, Options{Limits: l, NowMs: vNow})
		t.Logf("limits %+v -> %v", l, r.Code())
		_ = r // an empty list under a negative limit is accepted: a caller setting, not input
	}
	for _, now := range []int64{math.MaxInt64, math.MinInt64, 1} {
		b := `{"box_uid":"` + vUID + `","speedtests":[{"id":1,"ts":9223372036854775807,"cycle_ts":-9223372036854775808}],"ping_hours":[{"hour":9223372036854775807,"target":"x"}],"diagnostics":{"ts":9223372036854775807,"markdown":"m"}}`
		in, r := ParseIngest([]byte(b), Options{Limits: IngestLimits(), NowMs: now})
		if in != nil {
			var row SpeedRow
			it := in.Speedtests()
			for it.Next(&row) {
			}
			t.Logf("now=%d -> %v diag=%v", now, r.Code(), in.Diagnostics)
		} else {
			t.Logf("now=%d -> %v", now, r.Code())
		}
	}
}

func TestXIteratorAfterRefusedReparse(t *testing.T) {
	var in Ingest
	good := `{"box_uid":"` + vUID + `","speedtests":[{"id":1,"error":"aaa"},{"id":2,"error":"bbb"}],"diagnostics":{"ts":1,"markdown":"secret-of-box-A"}}`
	if r := in.Parse([]byte(good), vOpt()); r != RefNone {
		t.Fatal(r.Code())
	}
	it := in.Speedtests()
	var row SpeedRow
	it.Next(&row)
	if r := in.Parse([]byte(`{"box_uid":"nmb-zzzz-zzzz-zzzz","x":`), vOpt()); r == RefNone {
		t.Fatal("accepted")
	}
	if it.Next(&row) {
		t.Errorf("old iterator gave a row after a refused parse")
	}
	if it.Complete() {
		t.Errorf("old iterator complete")
	}
	if m := in.Markdown(nil); m != nil {
		t.Errorf("markdown of the earlier body after a refused parse: %q", m)
	}
	it2 := in.Speedtests()
	if it2.Next(&row) {
		t.Errorf("new iterator on refused decoder gave a row")
	}
	if in.BoxUID != "" {
		t.Errorf("box uid kept: %q", in.BoxUID)
	}
}

func TestXMarkdownMutatedBody(t *testing.T) {
	var in Ingest
	b := []byte(`{"box_uid":"` + vUID + `","diagnostics":{"ts":1,"markdown":"abcdef"}}`)
	if r := in.Parse(b, vOpt()); r != RefNone {
		t.Fatal(r.Code())
	}
	for k := range b {
		b[k] = '\\'
	}
	m := in.Markdown(nil)
	t.Logf("markdown after mutation: %d bytes", len(m))
	b = b[:0]
}
