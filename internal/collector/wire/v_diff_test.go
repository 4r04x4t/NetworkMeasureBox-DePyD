package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. The scanner and the decoders against encoding/json on generated and mutated values.

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

type dctx struct {
	name      string
	pre, post string
	textLimit int // > 0: a string or number V is read as a text of this limit
	get       func(out map[string]any) (any, bool)
}

func dContexts() []dctx {
	u := `{"box_uid":"` + vUID + `",`
	head := func(name string) func(map[string]any) (any, bool) {
		return func(out map[string]any) (any, bool) {
			h, _ := out["head"].(map[string]any)
			v, ok := h[name]
			return v, ok
		}
	}
	return []dctx{
		{name: "unknown", pre: u + `"zz":`, post: `}`},
		{name: "row-unknown", pre: u + `"speedtests":[{"id":1,"zz":`, post: `}]}`},
		{name: "flag", pre: u + `"share_diagnostics":`, post: `}`},
		{name: "box_name", pre: u + `"box_name":`, post: `}`, textLimit: 80, get: head("box_name")},
		{name: "markdown", pre: u + `"diagnostics":{"ts":1,"markdown":`, post: `}}`},
		{name: "correction-value", pre: u + `"corrections":[{"id":1,"field":"error","value":`, post: `}]}`, textLimit: 512,
			get: func(out map[string]any) (any, bool) {
				c, _ := out["corrections"].([]any)
				if len(c) != 1 {
					return nil, false
				}
				v := c[0].(map[string]any)["value"]
				return v, v != nil
			}},
		{name: "numbers", pre: u + `"speedtests":[{"id":1,"cycle_ts":`, post: `}]}`},
	}
}

func mutate(r *vRand, v []byte) []byte {
	out := append([]byte(nil), v...)
	for n := 1 + r.Intn(3); n > 0 && len(out) > 0; n-- {
		i := r.Intn(len(out))
		switch r.Intn(4) {
		case 0:
			out = append(out[:i], out[i+1:]...)
		case 1:
			out[i] = []byte(`"\{}[],:0e.-+ntfu` + "\x00\xff\x80")[r.Intn(20)]
		case 2:
			j := i + r.Intn(len(out)-i)
			out = append(out[:j:j], out[i:]...)
		default:
			ins := []byte(`"\{}[],:1`)[r.Intn(9)]
			out = append(out[:i:i], append([]byte{ins}, out[i:]...)...)
		}
	}
	return out
}

// diffBodies is how many generated bodies the differential test reads (the verifier ran
// 270,000 with other seeds; this is the part that runs with every test run).
const diffBodies = 20000

func TestVerifyDifferentialAgainstEncodingJSON(t *testing.T) {
	g := &dgen{r: newRand(20261202)}
	ctxs := dContexts()
	in := new(Ingest)
	counts := map[string]int{}
	for k := 0; k < diffBodies; k++ {
		g.special = false
		c := ctxs[g.r.Intn(len(ctxs))]
		v := diffValue(g, c)
		post := c.post
		if c.name == "numbers" {
			post = `,"loss_pct":` + string(v) + c.post
		}
		counts[diffOne(t, in, c, v, []byte(c.pre+string(v)+post))]++
	}
	if counts["valid and within the bounds"] == 0 || counts["valid, over a bound"] == 0 || counts["refused by encoding/json"] == 0 {
		t.Errorf("the generator did not reach every class of body: %v", counts)
	}
}

// diffValue is the value V of one case: generated, and sometimes mutated into something else.
func diffValue(g *dgen, c dctx) []byte {
	var v []byte
	if c.name == "numbers" && g.r.Intn(8) != 0 {
		v = []byte(g.number())
	} else {
		v = []byte(g.value(1))
	}
	if !g.special && g.r.Intn(4) == 0 {
		v = mutate(g.r, v)
	}
	return v
}

// diffOne reads one body and holds the result against encoding/json and the model of the
// bounds; it returns the class of the body.
func diffOne(t *testing.T, in *Ingest, c dctx, v, body []byte) string {
	t.Helper()
	r := in.Parse(body, vOpt())
	var out map[string]any
	if r == RefNone {
		out = ingestOutput(in)
	}
	if !json.Valid(nullified(body)) {
		if r == RefNone {
			t.Fatalf("%s: accepted a body encoding/json refuses: %q", c.name, body)
		}
		return "refused by encoding/json"
	}
	if !json.Valid(nullified(v)) {
		return "valid, but a mutation changed the structure around V" // only "no panic" is checked
	}
	viol := boundsOf(nullified(v))
	if len(viol) == 0 {
		if r != RefNone {
			t.Fatalf("%s: refused (%s) a body within every bound: %q", c.name, r.Code(), body)
		}
		dValues(t, c, v, out, body)
		return "valid and within the bounds"
	}
	if r == RefNone || !viol[r.Code()] {
		t.Fatalf("%s: %q, want one of %v: %q", c.name, r.Code(), viol, body)
	}
	return "valid, over a bound"
}

// dValues checks what was read from a valid V against independent conversions.
func dValues(t *testing.T, c dctx, v []byte, out map[string]any, body []byte) {
	t.Helper()
	nv := nullified(v)
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(nv))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		t.Fatalf("oracle: %v", err)
	}
	switch c.name {
	case "box_name", "correction-value":
		dText(t, c, v, decoded, out, body)
	case "markdown":
		dMarkdown(t, decoded, out, body)
	case "flag":
		if (out["share_diagnostics"] == true) != (string(bytes.TrimSpace(v)) == "true") {
			t.Fatalf("flag: %v for %q", out["share_diagnostics"], v)
		}
	case "numbers":
		dNumbers(t, v, decoded, !bytes.Equal(nv, v), out, body)
	}
}

// dText: a text member takes a string by the text rule and a number as its own text.
func dText(t *testing.T, c dctx, v []byte, decoded any, out map[string]any, body []byte) {
	t.Helper()
	got, ok := c.get(out)
	var want any
	switch x := decoded.(type) {
	case string:
		want = cleanCut(x, c.textLimit)
	case json.Number:
		if tv := strings.TrimSpace(string(v)); len(tv) <= maxNumberBytes {
			want = tv
		}
	}
	if (want == nil) != !ok || (ok && got != want) {
		t.Fatalf("%s: read %q (present %v), want %v: %q", c.name, got, ok, want, body)
	}
}

func dMarkdown(t *testing.T, decoded any, out map[string]any, body []byte) {
	t.Helper()
	d, _ := out["diagnostics"].(map[string]any)
	got, ok := d["markdown"].(string)
	s, isStr := decoded.(string)
	if isStr && (!ok || got != cleanCut(s, MaxMarkdown) || d["state"] != "ok") {
		t.Fatalf("markdown: read %q state %v, want %q: %q", got, d["state"], cleanCut(s, MaxMarkdown), body)
	}
	if !isStr && (ok || d["state"] != "no_text") {
		t.Fatalf("markdown: a value that is no string reads as %q, state %v: %q", got, d["state"], body)
	}
}

// dNumbers: the same number text in an integer member (cycle_ts) and a real member (loss_pct).
func dNumbers(t *testing.T, v []byte, decoded any, special bool, out map[string]any, body []byte) {
	t.Helper()
	rows, _ := out["speedtests"].([]any)
	if len(rows) != 1 {
		t.Fatalf("numbers: no row: %q", body)
	}
	row := rows[0].(map[string]any)
	wantInt, wantReal := numberOracle(v, decoded, special)
	if gi, ok := row["cycle_ts"]; (wantInt == nil) != !ok || (ok && gi != wantInt) {
		t.Fatalf("cycle_ts: %v (present %v), want %v: %q", gi, ok, wantInt, v)
	}
	gr, ok := row["loss_pct"]
	if (wantReal == nil) != !ok || (ok && gr != wantReal) {
		t.Fatalf("loss_pct: %v (present %v), want %v: %q", gr, ok, wantReal, v)
	}
	if f, isF := gr.(float64); isF && math.Signbit(f) {
		t.Fatalf("loss_pct is negative zero for %q", v)
	}
}

// numberOracle is what an integer member 0..2^53-1 and a real member 0..100 must hold for a
// number text: by arbitrary-precision arithmetic and by the standard library's conversion.
func numberOracle(v []byte, decoded any, special bool) (wantInt, wantReal any) {
	num, isNum := decoded.(json.Number)
	if !isNum || special || len(bytes.TrimSpace(v)) > maxNumberBytes {
		return nil, nil
	}
	if q, ok := bigTruncWide(string(num)); ok && q.Sign() >= 0 && q.Cmp(big.NewInt(maxID)) <= 0 {
		wantInt = float64(q.Int64())
	}
	if f, err := strconv.ParseFloat(string(num), 64); err == nil && !math.IsInf(f, 0) && f >= 0 && f <= 100 {
		wantReal = math.Abs(f)
	}
	return wantInt, wantReal
}

// bigTruncWide is bigTrunc for any exponent: beyond what big.Rat reads, a value is 0 (a zero
// mantissa, or a large negative exponent) or far outside every range.
func bigTruncWide(text string) (*big.Int, bool) {
	i := strings.IndexAny(text, "eE")
	if i < 0 {
		return bigTrunc(text)
	}
	exp, err := strconv.ParseInt(text[i+1:], 10, 64)
	if err == nil && exp > -2000 && exp < 2000 {
		return bigTrunc(text)
	}
	mant, ok := new(big.Rat).SetString(text[:i])
	if !ok {
		return nil, false
	}
	if mant.Sign() == 0 || strings.HasPrefix(text[i+1:], "-") {
		return new(big.Int), true
	}
	return new(big.Int).Lsh(big.NewInt(1), 200), true
}
