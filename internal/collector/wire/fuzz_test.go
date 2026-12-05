package wire

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// The fuzz targets of brief S-13 11.4 that belong to this step: FuzzScanner and one target per
// decoder (FuzzIngestBody, FuzzPollBody); FuzzBoxUID, FuzzAddress and FuzzDecimal are in the
// files of their rules. Corpora are seeded from the vectors.

func seedBodies(f *testing.F, op string) {
	f.Helper()
	for _, file := range loadVectors(f) {
		if file.Op != op {
			continue
		}
		for _, v := range file.Vectors {
			if body := vectorBody(f, v.Input); len(body) < 4096 {
				f.Add(body)
			}
		}
	}
}

// structuralRefusal: what a well-formed JSON value may still be refused for.
func structuralRefusal(r Refusal) bool {
	return r == RefDepth || r == RefDuplicate || r == RefNameTooLong || r == RefTooManyUnknown
}

// jsonDepth is the deepest nesting of arrays and objects in a well-formed JSON text.
func jsonDepth(data []byte) int {
	depth, deepest, inString := 0, 0, false
	for k := 0; k < len(data); k++ {
		switch c := data[k]; {
		case inString && c == '\\':
			k++
		case c == '"':
			inString = !inString
		case inString:
		case c == '[' || c == '{':
			if depth++; depth > deepest {
				deepest = depth
			}
		case c == ']' || c == '}':
			depth--
		}
	}
	return deepest
}

// scanWhole runs the bare scanner over data as one value, as the decoders do for a value they
// skip, and returns the refusal and where the scanner stopped.
func scanWhole(data []byte) (Refusal, int) {
	sc := &scanner{b: data}
	sc.ws()
	r := sc.skip(1, skipDepth)
	if r == RefNone {
		sc.ws()
		if sc.i != len(data) {
			r = RefInvalidJSON
		}
	}
	return r, sc.i
}

// FuzzScanner: the scanner against the standard library's JSON checker. It never panics and
// never moves past the body; what encoding/json calls valid it refuses only for depth, a
// duplicate name, a long name or too many names; what it accepts is valid JSON once the three
// non-finite tokens are set aside; a string it decodes equals the standard library's decoding;
// and the same bytes give the same answer whatever lies behind the slice.
func FuzzScanner(f *testing.F) {
	seedBodies(f, "ingest_decode")
	seedBodies(f, "poll_decode")
	for _, s := range []string{`"a\ud83d\ude00\ud83dz"`, `[NaN, -Infinity, {"a": [1e5, -0.0]}]`, `"\u0000\/\b"`, "\"\xff\xed\xa0\x80\"", `[[[[[[[[1]]]]]]]]`, `[[[[[[[[[1]]]]]]]]]`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r, pos := scanWhole(data)
		if pos < 0 || pos > len(data) {
			t.Fatalf("the scanner stopped at %d of %d bytes", pos, len(data))
		}
		padded := append(append(make([]byte, 0, len(data)+8), data...), `"}]1 ,`...)
		if r2, pos2 := scanWhole(padded[:len(data)]); r2 != r || pos2 != pos {
			t.Fatalf("bytes behind the slice changed the result: %s at %d, %s at %d", r.Code(), pos, r2.Code(), pos2)
		}
		valid := json.Valid(data)
		againstStdlib(t, data, r, valid)
		fuzzString(t, data, valid)
	})
}

// againstStdlib compares the scanner's verdict on data with encoding/json's.
func againstStdlib(t *testing.T, data []byte, r Refusal, valid bool) {
	t.Helper()
	if valid && r != RefNone && !structuralRefusal(r) {
		t.Fatalf("valid JSON refused as %s", r.Code())
	}
	if deep := jsonDepth(data) > skipDepth; valid && ((r == RefDepth && !deep) || (r == RefNone && deep)) {
		t.Fatalf("depth %d: %s", jsonDepth(data), r.Code())
	}
	nonFinite := bytes.Contains(data, []byte("NaN")) || bytes.Contains(data, []byte("Infinity"))
	if r == RefNone && !valid && !nonFinite {
		t.Fatalf("accepted what encoding/json refuses: %q", data)
	}
}

// fuzzString: when data is one JSON string, the scanner's decoding equals encoding/json's, and
// the text rule gives valid UTF-8 without control characters, cut at a boundary.
func fuzzString(t *testing.T, data []byte, valid bool) {
	trimmed := bytes.TrimSpace(data)
	if !valid || len(trimmed) < 2 || trimmed[0] != '"' {
		return
	}
	var want string
	if json.Unmarshal(trimmed, &want) != nil {
		return
	}
	sc := &scanner{b: trimmed}
	out := textOut{left: len(trimmed) * 3}
	if r := sc.str(&out); r != RefNone || out.cut || string(out.dst) != want || sc.i != len(trimmed) {
		t.Fatalf("string %q decodes to %q (%s), encoding/json gives %q", trimmed, out.dst, r.Code(), want)
	}
	for _, limit := range []int{0, 1, 3, 7, len(want)} {
		checkCut(t, trimmed, cleaned(want), limit)
	}
}

// checkCut: the text rule with a byte limit gives a prefix of the whole cleaned text, valid
// UTF-8 without control characters, and says whether something was cut.
func checkCut(t *testing.T, quoted []byte, whole string, limit int) {
	t.Helper()
	sc := &scanner{b: quoted}
	cut := textOut{left: limit, clean: true}
	_ = sc.str(&cut)
	if len(cut.dst) > limit || !utf8.Valid(cut.dst) || strings.ContainsFunc(string(cut.dst), isControl) {
		t.Fatalf("string %q cut to %d bytes gave %q", quoted, limit, cut.dst)
	}
	if cut.cut == (len(cut.dst) == len(whole)) {
		t.Fatalf("string %q: cut flag %v with %d of %d bytes kept", quoted, cut.cut, len(cut.dst), len(whole))
	}
	if !strings.HasPrefix(whole, string(cut.dst)) {
		t.Fatalf("string %q cut to %d bytes gave %q, no prefix of the whole text", quoted, limit, cut.dst)
	}
}

// cleaned applies the text rule's replacement to a whole text.
func cleaned(s string) string {
	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return utf8.RuneError
		}
		return r
	}, s)
}

// rewrite writes a decoded body out again as JSON, in the types the decoder gave.
func rewrite(t testing.TB, out map[string]any) []byte {
	t.Helper()
	body := withoutCounts(out)
	if head, ok := body["head"].(map[string]any); ok {
		delete(body, "head")
		for k, v := range head {
			body[k] = v
		}
	}
	if diag, ok := body["diagnostics"].(map[string]any); ok {
		d := map[string]any{}
		for k, v := range diag {
			d[k] = v
		}
		delete(d, "state")
		body["diagnostics"] = d
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func withoutCounts(out map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range out {
		if k != "skipped" && k != "failed" {
			m[k] = v
		}
	}
	return m
}

// FuzzIngestBody: no body makes the decoder panic or give a refusal outside its list; every
// accepted body keeps the invariants of checkIngest, reads the same whatever lies behind the
// slice, and gives the same rows when it is written out and scanned again.
func FuzzIngestBody(f *testing.F) {
	seedBodies(f, "ingest_decode")
	f.Fuzz(func(t *testing.T, data []byte) {
		in, r := decodeAll(t, data)
		padded := append(append(make([]byte, 0, len(data)+8), data...), `"}]}`...)
		in2, r2 := ParseIngest(padded[:len(data)], ingestOpts())
		if r2 != r {
			t.Fatalf("bytes behind the slice changed the result: %s, %s", r.Code(), r2.Code())
		}
		if r != RefNone {
			return
		}
		first := ingestOutput(in)
		if second := ingestOutput(in2); !reflect.DeepEqual(first, second) {
			t.Fatalf("two readings of one body differ:\n%v\n%v", first, second)
		}
		again, r := ParseIngest(rewrite(t, first), ingestOpts())
		if r != RefNone {
			t.Fatalf("the body written out again is refused: %s\n%s", r.Code(), rewrite(t, first))
		}
		back := ingestOutput(again)
		if back["skipped"] != nil || back["failed"] != nil {
			t.Fatalf("the body written out again has skipped or failed values: %v", back)
		}
		if want := withoutCounts(first); !reflect.DeepEqual(back, want) {
			t.Fatalf("written out and scanned again:\n got %v\nwant %v", back, want)
		}
	})
}

// FuzzPollBody: the same for the /api/poll decoder.
func FuzzPollBody(f *testing.F) {
	seedBodies(f, "poll_decode")
	f.Fuzz(func(t *testing.T, data []byte) {
		opt := Options{Limits: PollLimits(), NowMs: testNow}
		p, r := ParsePoll(data, opt)
		padded := append(append(make([]byte, 0, len(data)+8), data...), `"}]}`...)
		if _, r2 := ParsePoll(padded[:len(data)], opt); r2 != r {
			t.Fatalf("bytes behind the slice changed the result: %s, %s", r.Code(), r2.Code())
		}
		if r != RefNone {
			if p != nil || r > RefBoxUID {
				t.Fatalf("refusal %d with a body, or not a decoder's refusal", r)
			}
			return
		}
		st := p.Stats()
		n, ri, res := 0, p.Results(), Result{}
		for ri.Next(&res) {
			n++
			vals := [numResultFields]Value{{Kind: Int, I: res.ID}, res.OK, res.Message}
			checkValues(t, resultFields, vals[:])
		}
		if !BoxUIDValid([]byte(p.BoxUID)) || n != st.Elements[KindResult]-st.Skipped[KindResult] || st.Elements[KindResult] > MaxResults {
			t.Fatalf("poll of %q: %d results read, %d elements, %d skipped", p.BoxUID, n, st.Elements[KindResult], st.Skipped[KindResult])
		}
		first := pollOutput(p)
		again, r := ParsePoll(rewritePoll(t, first), opt)
		if r != RefNone {
			t.Fatalf("the poll written out again is refused: %s", r.Code())
		}
		if back := pollOutput(again); !reflect.DeepEqual(back, withoutCounts(first)) {
			t.Fatalf("written out and scanned again:\n got %v\nwant %v", back, withoutCounts(first))
		}
	})
}

// rewritePoll writes a decoded poll out again; ok goes back from 1 and 0 to true and false.
func rewritePoll(t testing.TB, out map[string]any) []byte {
	t.Helper()
	body := withoutCounts(out)
	if rows, ok := body["results"].([]any); ok {
		var results []any
		for _, raw := range rows {
			m := map[string]any{}
			for k, v := range raw.(map[string]any) {
				m[k] = v
			}
			if v, has := m["ok"]; has {
				m["ok"] = v == float64(1)
			}
			results = append(results, m)
		}
		body["results"] = results
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
