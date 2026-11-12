package goldenfile

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Classes of a differential result (5.5).
const (
	ClassKnown         = "known"
	ClassFinding       = "finding"
	ClassNotApplicable = "not applicable"
)

// SideRecording names the recorded frames of an exchange input in a result: the Python side of
// an exchange is its recording (5.1, 5.5).
const SideRecording = "recording"

// Result is one row of the differential report: a difference between two sides (or a side and
// the recording of an exchange) on one input, or an input a side did not accept.
type Result struct {
	Input  string
	Group  string
	Field  string
	Sides  []string
	Values map[string]string
	// Expected is the case's expected value at Field, when the input is a case with an expected
	// output and the comparison tells that value; nil otherwise.
	Expected *string
	Class    string
	Faults   []string
}

// KnownCase is what the review of a case says of the differential input that is that case: the
// verdict, the faults of Python there and the expected output.
type KnownCase struct {
	Verdict  string
	Faults   []string
	Expected Observed
}

// pythonWrong: the review names a fault of Python (or of the recording) there.
func (k KnownCase) pythonWrong() bool {
	return (k.Verdict == VerdictPythonWrong || k.Verdict == VerdictNotComparable) && len(k.Faults) > 0
}

// Known maps an input id to the reviewed case it is (the same input, not only the same file
// name). A difference between Python (or an exchange's recording) and another side is known only
// when the review says Python is wrong there and that other side gives the expected output: then
// Python is the side that differs, as the review says. When the other side differs from expected
// too, it is a finding of that side.
type Known map[string]KnownCase

// DiffInput is one input of a differential run: its file name and the decoded input.
type DiffInput struct {
	ID    string
	Input *RawInput
}

// CompareSides compares every pair of sides on every input, and each side's frames of an exchange
// input with the recording. lines maps a side to its lines in input order (nil for a side that
// accepted none); accepted maps a side to the input ids it was sent.
func CompareSides(group string, inputs []DiffInput, sides []string, lines map[string][]*Line, accepted map[string][]string, known Known) []Result {
	var out []Result
	byID := indexLines(lines)
	for _, in := range inputs {
		for _, s := range sides {
			if !contains(accepted[s], in.ID) {
				out = append(out, Result{Input: in.ID, Group: group, Sides: []string{s}, Class: ClassNotApplicable})
			}
		}
		for i := 0; i < len(sides); i++ {
			for j := i + 1; j < len(sides); j++ {
				out = append(out, comparePair(group, in, sides[i], sides[j], byID, known)...)
			}
		}
		out = append(out, compareRecording(group, in, sides, byID, known)...)
	}
	return out
}

func indexLines(lines map[string][]*Line) map[string]map[string]*Line {
	byID := map[string]map[string]*Line{}
	for side, ls := range lines {
		byID[side] = map[string]*Line{}
		for _, l := range ls {
			byID[side][l.ID] = l
		}
	}
	return byID
}

// pairRows is one compared pair: the input, the two sides and their results in compared form,
// and the case the input is (nil when it is none).
type pairRows struct {
	group, id, a, b string
	oa, ob          Observed
	k               *KnownCase
	known           bool
}

// rows turns the differences of side b against side a into report rows.
func (p pairRows) rows(diffs []Diff) []Result {
	var out []Result
	for _, d := range diffs {
		r := Result{Input: p.id, Group: p.group, Field: d.ReportPath(), Sides: []string{p.a, p.b},
			Values: map[string]string{p.a: d.Want, p.b: d.Got}, Class: ClassFinding}
		if p.k != nil {
			r.Expected = expectedAt(p.k.Expected, d, p.oa, p.ob)
			if p.known {
				r.Class, r.Faults = ClassKnown, p.k.Faults
			}
		}
		out = append(out, r)
	}
	return out
}

func comparePair(group string, in DiffInput, a, b string, byID map[string]map[string]*Line, known Known) []Result {
	la, okA := byID[a][in.ID]
	lb, okB := byID[b][in.ID]
	if !okA || !okB {
		return nil
	}
	p := pairRows{group: group, id: in.ID, a: a, b: b}
	p.oa, p.ob = pairForm(in.Input, la.Observed(), lb.Observed())
	if k, ok := known[in.ID]; ok {
		p.k, p.known = &k, pythonOnlyDiffers(k, a, b, p.oa, p.ob)
	}
	return p.rows(CompareObserved(p.oa, p.ob))
}

// compareRecording compares each side's frames of an exchange input with the recording (5.5):
// known when the review says the recording is wrong there and the side gives the expected output.
func compareRecording(group string, in DiffInput, sides []string, byID map[string]map[string]*Line, known Known) []Result {
	if in.Input == nil || in.Input.Kind != KindExchange {
		return nil
	}
	var out []Result
	for _, s := range sides {
		l, ok := byID[s][in.ID]
		if !ok {
			continue
		}
		p := pairRows{group: group, id: in.ID, a: SideRecording, b: s, oa: Observed{Encoding: EncNone, Frames: in.Input.Frames}}
		p.ob = l.Observed()
		p.ob.Frames = withSpans(orEmpty(p.ob.Frames), nil)
		if k, ok := known[in.ID]; ok {
			p.k, p.known = &k, k.pythonWrong() && len(CompareObserved(k.Expected, p.ob)) == 0
		}
		out = append(out, p.rows(FrameDiffs(p.oa.Frames, p.ob.Frames))...)
	}
	return out
}

// pythonOnlyDiffers: the review says Python is wrong there, one of the pair is Python and the
// other gives the case's expected output.
func pythonOnlyDiffers(k KnownCase, a, b string, oa, ob Observed) bool {
	other := ob
	switch {
	case !k.pythonWrong():
		return false
	case a == "python":
	case b == "python":
		other = oa
	default:
		return false
	}
	return len(CompareObserved(k.Expected, other)) == 0
}

// pairForm makes a pair comparable both ways: a log is compared only when both sides record one;
// calls and frames given by one side only are compared against an empty list; the frames of both
// sides carry the length-only fields of the input's recording, never their own (so the result
// does not depend on the order of the sides); a --help input is compared by properties.
func pairForm(in *RawInput, a, b Observed) (Observed, Observed) {
	if a.Log == nil || b.Log == nil {
		a.Log, b.Log = nil, nil
	}
	if (a.Calls == nil) != (b.Calls == nil) {
		a.Calls, b.Calls = orEmpty(a.Calls), orEmpty(b.Calls)
	}
	if (a.Frames == nil) != (b.Frames == nil) {
		a.Frames, b.Frames = orEmpty(a.Frames), orEmpty(b.Frames)
	}
	var recorded []RawFrame
	if in != nil && in.Kind == KindExchange {
		recorded = in.Frames
	}
	a.Frames, b.Frames = withSpans(a.Frames, recorded), withSpans(b.Frames, nil)
	if IsHelp(in) {
		return propertiesPair(a, b)
	}
	return a, b
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// expectedAt is the case's expected value at the field of a difference d between sides a and b:
// the value of the side that equals expected at that field, or the expected value that the
// comparison with one side names there; nil when neither tells it.
func expectedAt(want Observed, d Diff, oa, ob Observed) *string {
	eb, ea := CompareObserved(want, ob), CompareObserved(want, oa)
	switch {
	case !touches(eb, d.Path):
		return &d.Got
	case !touches(ea, d.Path):
		return &d.Want
	}
	for _, e := range append(eb, ea...) {
		if e.Path == d.Path {
			return &e.Want
		}
	}
	return nil
}

// touches: a difference at the field of path, inside it or around it.
func touches(diffs []Diff, path string) bool {
	for _, e := range diffs {
		if related(fieldOf(e.Path), fieldOf(path)) {
			return true
		}
	}
	return false
}

// fieldOf is the field a difference is about: a text difference names its first differing byte
// ("output (byte 7)" is about output), a frame's direction and data are one frame ("frame 2"),
// and a different encoding is about the whole output.
func fieldOf(p string) string {
	if i := strings.Index(p, " (byte "); i >= 0 {
		return p[:i]
	}
	if strings.HasPrefix(p, "frame ") {
		return strings.TrimSuffix(strings.TrimSuffix(p, " dir"), " data")
	}
	if p == "encoding" {
		return "output"
	}
	return p
}

// related: one field is the other or lies inside it.
func related(p, q string) bool {
	if len(p) > len(q) {
		p, q = q, p
	}
	return strings.HasPrefix(q, p) && (len(q) == len(p) || strings.ContainsRune(".[", rune(q[len(p)])))
}

// Counts returns the number of results per class.
func Counts(results []Result) map[string]int {
	c := map[string]int{ClassKnown: 0, ClassFinding: 0, ClassNotApplicable: 0}
	for _, r := range results {
		c[r.Class]++
	}
	return c
}

// WriteReport writes report.tsv and summary.md into dir (under build/differential/, never
// committed): one row per result with the input, group and field, one column per side, the
// expected value and the class (5.5). Values are written as SHA-256 prefixes, never as text, so
// the report cannot carry a value the privacy scan would flag (5.4); "-" marks a side not in the
// row, "n/a" the side of a not applicable row.
func WriteReport(dir string, results []Result) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sides := reportSides(results)
	var tsv strings.Builder
	tsv.WriteString(strings.Join(append(append([]string{"input", "group", "field"}, sides...), "expected", "class", "faults"), "\t") + "\n")
	for _, r := range sortedResults(results) {
		cells := []string{r.Input, r.Group, dashIfEmpty(r.Field)}
		for _, s := range sides {
			cells = append(cells, sideCell(r, s))
		}
		cells = append(cells, expectedCell(r), r.Class, dashIfEmpty(strings.Join(r.Faults, ",")))
		tsv.WriteString(strings.Join(cells, "\t") + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "report.tsv"), []byte(tsv.String()), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "summary.md"), []byte(summary(results)), 0o600)
}

// reportSides lists the sides of the results: python, go, c, the mixed states, the recording.
func reportSides(results []Result) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range results {
		for _, s := range r.Sides {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	rank := func(s string) int {
		order := map[string]int{"python": 0, "go": 1, "c": 2, SideRecording: 4}
		if n, ok := order[s]; ok {
			return n
		}
		return 3
	}
	sort.Slice(out, func(i, j int) bool {
		if rank(out[i]) != rank(out[j]) {
			return rank(out[i]) < rank(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func sideCell(r Result, side string) string {
	if !contains(r.Sides, side) {
		return "-"
	}
	v, ok := r.Values[side]
	if !ok {
		return "n/a"
	}
	return sha256Hex([]byte(v))[:16]
}

func expectedCell(r Result) string {
	if r.Expected == nil {
		return "-"
	}
	return sha256Hex([]byte(*r.Expected))[:16]
}

// sortedResults puts the findings first, then known differences, then not applicable.
func sortedResults(results []Result) []Result {
	rank := map[string]int{ClassFinding: 0, ClassKnown: 1, ClassNotApplicable: 2}
	out := append([]Result{}, results...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Class] < rank[out[j].Class] })
	return out
}

func summary(results []Result) string {
	c := Counts(results)
	var b strings.Builder
	b.WriteString("# Differential run\n\n")
	fmt.Fprintf(&b, "| Class | Count |\n| :--- | ---: |\n| finding | %d |\n| known | %d |\n| not applicable | %d |\n\n",
		c[ClassFinding], c[ClassKnown], c[ClassNotApplicable])
	if c[ClassFinding] > 0 {
		b.WriteString("## Findings\n\n")
		for _, r := range sortedResults(results) {
			if r.Class == ClassFinding {
				fmt.Fprintf(&b, "- %s (%s): %s, sides %s\n", r.Input, r.Group, r.Field, strings.Join(r.Sides, " / "))
			}
		}
	}
	return b.String()
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
