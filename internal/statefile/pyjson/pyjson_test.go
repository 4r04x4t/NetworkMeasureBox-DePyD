package pyjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// vectorFile is the form of spec/vectors/files/pyjson-*.json (F-07's vector file form).
type vectorFile struct {
	Area    string `json:"area"`
	Op      string `json:"op"`
	Vectors []struct {
		ID    string `json:"id"`
		Input struct {
			Value  string `json:"value"`
			Indent *int   `json:"indent"`
		} `json:"input"`
		Expect struct {
			Output struct {
				Text string `json:"text"`
			} `json:"output"`
		} `json:"expect"`
	} `json:"vectors"`
}

// T-C03-85 (part of T-FILE-10; O-F04-347): every pyjson vector: the indent form, the float repr
// cases, ensure_ascii with a non-BMP character; the expected texts are CPython's json.dumps.
func TestPyJSONVectors(t *testing.T) {
	files, err := filepath.Glob("../../../spec/vectors/files/pyjson-*.json")
	if err != nil || len(files) < 4 {
		t.Fatalf("vector files %v, %v", files, err)
	}
	n := 0
	for _, file := range files {
		raw, err := os.ReadFile(file) // #nosec G304 -- a vector file of spec/vectors/files
		if err != nil {
			t.Fatal(err)
		}
		var vf vectorFile
		if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "files" || vf.Op != "pyjson" {
			t.Fatalf("%s: %v (%s/%s)", file, err, vf.Area, vf.Op)
		}
		for _, v := range vf.Vectors {
			value, err := pyValue(v.Input.Value)
			if err != nil {
				t.Fatalf("%s: input: %v", v.ID, err)
			}
			got, err := encodeFor(value, v.Input.Indent)
			if err != nil || string(got) != v.Expect.Output.Text {
				t.Errorf("%s:\n got %q (%v)\nwant %q", v.ID, got, err, v.Expect.Output.Text)
			}
			n++
		}
	}
	if n < 20 {
		t.Fatalf("only %d vectors ran", n)
	}
}

func encodeFor(v any, indent *int) ([]byte, error) {
	if indent == nil {
		return Encode(v)
	}
	return EncodeIndent(v, *indent)
}

// pyValue reads a vector's value text as Python's json.loads does: member order kept, a number
// with a fraction or an exponent a float, any other an int.
func pyValue(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data")
	}
	return v, nil
}

func readValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			return readObject(dec)
		}
		return readArray(dec)
	case json.Number:
		return number(t)
	}
	return tok, nil
}

func readObject(dec *json.Decoder) (any, error) {
	o := Object{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err
		}
		v, err := readValue(dec)
		if err != nil {
			return nil, err
		}
		o = append(o, Member{Key: k.(string), Value: v})
	}
	_, err := dec.Token()
	return o, err
}

func readArray(dec *json.Decoder) (any, error) {
	a := []any{}
	for dec.More() {
		v, err := readValue(dec)
		if err != nil {
			return nil, err
		}
		a = append(a, v)
	}
	_, err := dec.Token()
	return a, err
}

func number(n json.Number) (any, error) {
	if strings.ContainsAny(string(n), ".eE") {
		return strconv.ParseFloat(string(n), 64)
	}
	if v, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		return v, nil
	}
	return strconv.ParseUint(string(n), 10, 64)
}

// What json.dumps would write but is not JSON, what a Python str cannot hold, and an object with a
// key given twice (which no Python dict is; review round 1) are refused.
func TestPyJSONRefuses(t *testing.T) {
	for _, v := range []any{math.NaN(), math.Inf(1), math.Inf(-1), "\xff", Object{{Key: "\xfe", Value: 1}},
		float32(1), map[string]any{"a": 1}, struct{}{}, Object{{Key: "a", Value: 1}, {Key: "a", Value: 2}},
		[]any{Object{{Key: "b"}, {Key: "b"}}}} {
		if _, err := Encode(v); err == nil {
			t.Errorf("Encode(%#v) accepted", v)
		}
	}
	deep := any(1)
	for i := 0; i <= maxDepth+1; i++ {
		deep = []any{deep}
	}
	if _, err := Encode(deep); err == nil {
		t.Error("nesting past the limit accepted")
	}
	if _, err := EncodeIndent(1, -1); err == nil {
		t.Error("a negative indent accepted")
	}
}

// FuzzPyJSON (brief 6.2): the encoder's output of any value built from the fuzz input is ASCII,
// valid strict JSON, and reads back to the same value (floats bit for bit).
func FuzzPyJSON(f *testing.F) {
	f.Add("key", "välue\x01\U0001F600", 1.5, int64(-3), true, 2)
	f.Add("", "", 1e16, int64(0), false, -1)
	f.Add("a\"b", "\\/", 5e-324, int64(9007199254740993), true, 0)
	f.Fuzz(func(t *testing.T, key, s string, fl float64, n int64, b bool, indent int) {
		if math.IsNaN(fl) || math.IsInf(fl, 0) {
			return
		}
		v := Object{{Key: key, Value: []any{s, fl, n, b, nil, Object{}}}}
		var out []byte
		var err error
		if indent >= 0 && indent <= 8 {
			out, err = EncodeIndent(v, indent)
		} else {
			out, err = Encode(v)
		}
		if err != nil {
			if utf8.ValidString(key) && utf8.ValidString(s) {
				t.Fatalf("Encode failed on valid input: %v", err)
			}
			return
		}
		checkRoundTrip(t, out, key, s, fl, n, b)
	})
}

func checkRoundTrip(t *testing.T, out []byte, key, s string, fl float64, n int64, b bool) {
	t.Helper()
	for _, c := range out {
		if c >= 0x80 {
			t.Fatalf("non-ASCII byte in %q", out)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var back map[string][]any
	if err := dec.Decode(&back); err != nil {
		t.Fatalf("output %q does not parse: %v", out, err)
	}
	got := back[key]
	if len(got) != 6 || got[0] != s || got[3] != b || got[4] != nil {
		t.Fatalf("read back %#v from %q", got, out)
	}
	f, err := got[1].(json.Number).Float64()
	if err != nil || math.Float64bits(f) != math.Float64bits(fl) {
		t.Fatalf("float %v read back as %v (%q)", fl, got[1], out)
	}
	if got[2].(json.Number).String() != strconv.FormatInt(n, 10) {
		t.Fatalf("int %d read back as %v", n, got[2])
	}
}
