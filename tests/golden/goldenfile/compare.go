package goldenfile

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"unicode/utf8"
)

// Diff is one difference between two results: the field path and the two values as text.
type Diff struct {
	Path string
	Want string
	Got  string
	// Safe is Path with every object key of an output replaced by a hash prefix, for the
	// differential report: a key can be data, such as an address (5.4). "" when Path names no key.
	Safe string
}

// ReportPath is the field path the differential report may print.
func (d Diff) ReportPath() string {
	if d.Safe != "" {
		return d.Safe
	}
	return d.Path
}

// jsonPath is a field path in its two forms: as the gate prints it and with hashed keys.
type jsonPath struct{ plain, safe string }

func (p jsonPath) key(k string) jsonPath {
	return jsonPath{p.plain + "." + k, p.safe + ".#" + sha256Hex([]byte(k))[:12]}
}

func (p jsonPath) index(i int) jsonPath {
	return jsonPath{fmt.Sprintf("%s[%d]", p.plain, i), fmt.Sprintf("%s[%d]", p.safe, i)}
}

func (p jsonPath) diff(want, got string) Diff {
	return Diff{Path: p.plain, Want: want, Got: got, Safe: p.safe}
}

func (d Diff) String() string {
	return fmt.Sprintf("%s: want %s, got %s", d.Path, d.Want, d.Got)
}

// Observed is the comparable form of a result of any side: the expected field of a case, a native
// Output, a Python run, or a protocol line. Nil Log, Calls and Frames mean "not given": they are
// compared only when the wanted side gives them. Events are the audit events a side recorded (the
// Python driver only; nil for the others); they are compared only as the events property of a
// --help case (properties.go).
type Observed struct {
	Encoding string
	Output   any
	ErrKind  *string
	Log      []LogRecord
	Calls    []Call
	Frames   []RawFrame
	Events   []Event
}

// ObservedOfExpected is the expected field in comparable form.
func ObservedOfExpected(e *Expected) Observed {
	return Observed{Encoding: e.Encoding, Output: e.Output, ErrKind: e.ErrorKind, Log: e.Log, Calls: e.Calls, Frames: e.Frames}
}

// ObservedOfPython maps a Python run: its exception type goes through the case's table to the
// native error kind; a type without an entry stays "python:<type>", so it never equals one.
func ObservedOfPython(r *PythonRun, errorKinds map[string]string) Observed {
	o := Observed{Encoding: r.Encoding, Output: r.Output, Log: r.Log, Calls: r.Calls, Frames: r.Frames, Events: r.Events}
	if r.Exception != nil {
		k, ok := errorKinds[*r.Exception]
		if !ok {
			k = "python:" + *r.Exception
		}
		o.ErrKind = &k
	}
	return o
}

// ObservedOfOutput maps a native Output; a text output that is not valid UTF-8 stays as hex, so
// it differs from every text.
func ObservedOfOutput(out Output) (Observed, error) {
	o := Observed{Encoding: out.Kind, Log: out.Log, Calls: out.Calls}
	if out.ErrKind != "" {
		k := out.ErrKind
		o.ErrKind = &k
	}
	if out.Frames != nil {
		o.Frames = rawFrames(out.Frames)
	}
	switch out.Kind {
	case EncText:
		if !utf8.Valid(out.Data) {
			o.Encoding, o.Output = EncHex, hex.EncodeToString(out.Data)
			return o, nil
		}
		o.Output = string(out.Data)
	case EncHex:
		o.Output = hex.EncodeToString(out.Data)
	case EncJSON:
		tree, err := ToTree(out.Value)
		if err != nil {
			return o, fmt.Errorf("goldenfile: output value: %w", err)
		}
		o.Output = tree
	case EncNone:
	default:
		return o, fmt.Errorf("goldenfile: output kind %q is not utf-8, hex, json or none", out.Kind)
	}
	return o, nil
}

// rawFrames writes a side's frames; a side's frame carries no length-only field (Frame.LengthOnly
// of an adapter's output is dropped): those fields belong to the recorded frame (5.5).
func rawFrames(frames []Frame) []RawFrame {
	out := make([]RawFrame, len(frames))
	for i, f := range frames {
		out[i] = RawFrame{Dir: f.Dir, Data: hex.EncodeToString(f.Data), Note: f.Note}
	}
	return out
}

// CompareObserved returns every difference of got against want (5.5 normalisation table): text
// and hex byte for byte, JSON by value with numbers as exact decimals, the error kind exactly,
// and the log, recorded calls and frames when want gives them; a want of encoding properties (a
// --help case) is compared by properties only.
func CompareObserved(want, got Observed) []Diff {
	if want.Encoding == EncProperties {
		return propertyDiffs(want, got)
	}
	var d []Diff
	if want.Encoding != got.Encoding {
		d = append(d, Diff{Path: "encoding", Want: want.Encoding, Got: got.Encoding})
	} else if want.Encoding == EncJSON {
		jsonDiffs(want.Output, got.Output, jsonPath{"output", "output"}, &d)
	} else if !sameScalar(want.Output, got.Output) {
		d = append(d, textDiff("output", want.Output, got.Output))
	}
	if errText(want.ErrKind) != errText(got.ErrKind) {
		d = append(d, Diff{Path: "error_kind", Want: errText(want.ErrKind), Got: errText(got.ErrKind)})
	}
	if want.Log != nil {
		d = append(d, listDiffs("log", want.Log, got.Log)...)
	}
	if want.Calls != nil {
		d = append(d, listDiffs("calls", want.Calls, got.Calls)...)
	}
	if want.Frames != nil {
		d = append(d, FrameDiffs(want.Frames, got.Frames)...)
	}
	return d
}

func sameScalar(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok || bok {
		return aok && bok && as == bs
	}
	return a == nil && b == nil
}

func errText(k *string) string {
	if k == nil {
		return "none"
	}
	return *k
}

// textDiff names the first differing byte, so a long output is not printed whole.
func textDiff(path string, want, got any) Diff {
	ws, _ := want.(string)
	gs, _ := got.(string)
	i := firstByteDiff([]byte(ws), []byte(gs))
	return Diff{Path: fmt.Sprintf("%s (byte %d)", path, i), Want: excerpt(ws, i), Got: excerpt(gs, i)}
}

func excerpt(s string, at int) string {
	const span = 24
	lo := max(0, at-span)
	hi := min(len(s), at+span)
	return fmt.Sprintf("%q (%d bytes)", s[lo:hi], len(s))
}

// listDiffs compares two lists element by element through their JSON form.
func listDiffs[T any](path string, want, got []T) []Diff {
	if len(want) != len(got) {
		return []Diff{{Path: path, Want: fmt.Sprintf("%d entries", len(want)), Got: fmt.Sprintf("%d entries", len(got))}}
	}
	var out []Diff
	for i := range want {
		w, _ := json.Marshal(want[i])
		g, _ := json.Marshal(got[i])
		if !bytes.Equal(w, g) {
			out = append(out, Diff{Path: fmt.Sprintf("%s[%d]", path, i), Want: string(w), Got: string(g)})
		}
	}
	return out
}

// jsonDiffs compares two trees by value: numbers as exact rationals (1 = 1.0), strings, booleans,
// null, arrays in order and objects by key set exactly.
func jsonDiffs(want, got any, path jsonPath, d *[]Diff) {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			*d = append(*d, path.diff("an object", describe(got)))
			return
		}
		objectDiffs(w, g, path, d)
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			*d = append(*d, path.diff(fmt.Sprintf("an array of %d", len(w)), describe(got)))
			return
		}
		for i := range w {
			jsonDiffs(w[i], g[i], path.index(i), d)
		}
	case json.Number:
		if !numberEqual(w, got) {
			*d = append(*d, path.diff(string(w), describe(got)))
		}
	default:
		if want != got {
			*d = append(*d, path.diff(describe(want), describe(got)))
		}
	}
}

func objectDiffs(w, g map[string]any, path jsonPath, d *[]Diff) {
	keys := map[string]bool{}
	for k := range w {
		keys[k] = true
	}
	for k := range g {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		wv, wok := w[k]
		gv, gok := g[k]
		if wok != gok {
			*d = append(*d, path.key(k).diff(presence(wok), presence(gok)))
			continue
		}
		jsonDiffs(wv, gv, path.key(k), d)
	}
}

func presence(ok bool) string {
	if ok {
		return "present"
	}
	return "absent"
}

func numberEqual(w json.Number, got any) bool {
	g, ok := got.(json.Number)
	if !ok {
		return false
	}
	a, aok := new(big.Rat).SetString(string(w))
	b, bok := new(big.Rat).SetString(string(g))
	return aok && bok && a.Cmp(b) == 0
}

func describe(v any) string {
	line, err := CanonicalLine(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	if len(line) > 80 {
		return fmt.Sprintf("%s... (%d bytes)", line[:80], len(line))
	}
	return string(line)
}

// FrameDiffs compares exchange frames in order (5.5): frame count and direction exactly, bytes
// exactly except the length-only fields of the wanted frame (the recorded or expected one), which
// must only have the same length (the whole frame then must have the same length). The
// length-only fields of got are never used: a side cannot mask its own bytes.
func FrameDiffs(want, got []RawFrame) []Diff {
	var d []Diff
	if len(want) != len(got) {
		d = append(d, Diff{Path: "frames", Want: fmt.Sprintf("%d frames", len(want)), Got: fmt.Sprintf("%d frames", len(got))})
	}
	for i := 0; i < min(len(want), len(got)); i++ {
		name := fmt.Sprintf("frame %d", i+1)
		if want[i].Dir != got[i].Dir {
			d = append(d, Diff{Path: name + " dir", Want: want[i].Dir, Got: got[i].Dir})
			continue
		}
		if !frameEqual(want[i].Data, got[i].Data, want[i].LengthOnly) {
			d = append(d, Diff{Path: name + " data", Want: want[i].Data, Got: got[i].Data})
		}
	}
	return d
}

// frameEqual compares two frames' hex data outside the length-only spans. It fails closed on
// what the loaders refuse: data that is not hex equals nothing, and a span that does not lie
// inside the frame masks nothing.
func frameEqual(want, got string, spans []Span) bool {
	w, errW := hex.DecodeString(want)
	g, errG := hex.DecodeString(got)
	if errW != nil || errG != nil {
		return false
	}
	if len(spans) == 0 {
		return bytes.Equal(w, g)
	}
	if len(w) != len(g) {
		return false
	}
	masked := make([]bool, len(w))
	for _, s := range spans {
		if !s.inside(len(w)) {
			continue
		}
		for j := s.Offset; j < s.Offset+s.Length; j++ {
			masked[j] = true
		}
	}
	for j := range w {
		if !masked[j] && w[j] != g[j] {
			return false
		}
	}
	return true
}

// inside reports whether the span lies inside a frame of n bytes. Offset and length are compared
// without their sum, which overflows int on 32-bit ARM.
func (s Span) inside(n int) bool {
	return s.Offset >= 0 && s.Length > 0 && s.Offset <= n && s.Length <= n-s.Offset
}

// withSpans returns a copy of a side's frames carrying the length-only fields of the recorded
// frame at the same position (none where recorded has no frame); the side's own fields are
// dropped. nil stays nil (not given).
func withSpans(frames, recorded []RawFrame) []RawFrame {
	if frames == nil {
		return nil
	}
	out := make([]RawFrame, len(frames))
	for i, f := range frames {
		f.LengthOnly = nil
		if i < len(recorded) {
			f.LengthOnly = recorded[i].LengthOnly
		}
		out[i] = f
	}
	return out
}
