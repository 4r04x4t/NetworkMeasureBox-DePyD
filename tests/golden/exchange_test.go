package golden

import (
	"fmt"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

// Exchange cases (brief 5.1 exchange kind, 5.5 gate use; REQ-RM-0063, REQ-RM-0141): the Python side
// of an exchange is its recording, so a case has no python field and its review is held against
// input.frames; such a case gates like any other (verifier F-05a round 2, blocking 3).

const plantedExchangeGroup = "plantex\tX-91\t-\texchange\t-\t-\t-\t-\t-\t-\t-\n"

func init() { goldenfile.Register("plantex", echoExchange{}) }

// echoExchange plays the server of the toy echo protocol of T-DIFF-6: every frame to the box comes
// back from the box.
type echoExchange struct{}

func (echoExchange) Accepts() (kinds, calls []string) { return []string{goldenfile.KindExchange}, nil }

func (echoExchange) Run(in goldenfile.Input) (goldenfile.Output, error) {
	var out []goldenfile.Frame
	for _, f := range in.Frames {
		if f.Dir == goldenfile.DirToBox {
			out = append(out, f, goldenfile.Frame{Dir: goldenfile.DirFromBox, Data: f.Data})
		}
	}
	return goldenfile.Output{Kind: goldenfile.EncNone, Frames: out}, nil
}

func recording(fromBox string, spans ...goldenfile.Span) []goldenfile.RawFrame {
	return []goldenfile.RawFrame{{Dir: goldenfile.DirToBox, Data: "6869"}, {Dir: goldenfile.DirFromBox, Data: fromBox, LengthOnly: spans}}
}

// exchangeCase is a reviewed "same" exchange case of group plantex: no python field, the
// recording as expected, python_sha256 of the recording.
func (p *plant) exchangeCase(name string, rec []goldenfile.RawFrame) *goldenfile.Case {
	p.t.Helper()
	p.write("golden/groups.tsv", plantedGroups+plantedExchangeGroup)
	c := p.baseCase(name)
	c.ID, c.Group = "plantex/"+name, "plantex"
	c.Input = goldenfile.RawInput{Kind: goldenfile.KindExchange, Role: goldenfile.RoleServer, Frames: rec}
	c.Python, c.Provenance = nil, nil
	c.Review.Verdict, c.Review.KF = goldenfile.VerdictSame, []string{}
	c.Expected = &goldenfile.Expected{Encoding: goldenfile.EncNone, Frames: rec}
	p.reviewReference(c)
	return c
}

func (p *plant) reviewReference(c *goldenfile.Case) {
	p.t.Helper()
	h, ok, err := goldenfile.ReferenceSHA256(c)
	if err != nil || !ok {
		p.t.Fatalf("reference hash: %v %v", ok, err)
	}
	c.Review.PythonSHA256 = &h
}

func TestExchangeCaseGates(t *testing.T) {
	p := newPlant(t)
	c, err := p.load(p.exchangeCase("echo", recording("6869")), "")
	if err != nil || !c.Gating() {
		t.Fatalf("a same exchange case: %v, gating %v", err, c != nil && c.Gating())
	}
	wrong := p.exchangeCase("wrong", recording("6869"))
	wrong.Review.Verdict, wrong.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
	wrong.Expected.Frames = recording("686a")
	if c, err := p.load(wrong, ""); err != nil || !c.Gating() {
		t.Errorf("a python_wrong exchange case whose expected differs from the recording: %v", err)
	}
	refusals := []struct {
		name, want string
		edit       func(*goldenfile.Case)
	}{
		{"python field", "no python field", func(c *goldenfile.Case) { c.Python, c.Provenance = p.baseCase("x").Python, p.baseCase("x").Provenance }},
		{"no python_sha256", "python_sha256", func(c *goldenfile.Case) { c.Review.PythonSHA256 = nil }},
		{"same, expected not the recording", "differs from python", func(c *goldenfile.Case) { c.Expected.Frames = recording("686a") }},
		{"same, masked but other spans", "not the recording", func(c *goldenfile.Case) {
			c.Expected.Frames = recording("0000", goldenfile.Span{Offset: 0, Length: 2, Reason: "nonce"})
		}},
		{"python_wrong, expected equals the recording", "frozen", func(c *goldenfile.Case) {
			c.Review.Verdict, c.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
		}},
		{"python_wrong, expected equal inside its own nonce field", "frozen", func(c *goldenfile.Case) {
			c.Review.Verdict, c.Review.KF = goldenfile.VerdictPythonWrong, []string{"KF-0901"}
			c.Expected.Frames = recording("0000", goldenfile.Span{Offset: 0, Length: 2, Reason: "nonce"})
		}},
	}
	for _, r := range refusals {
		c := p.exchangeCase("refused", recording("6869"))
		r.edit(c)
		p.mustRefuse(r.name, c, r.want)
	}
}

// Rule 6 c for an exchange: a recording changed after the review makes the case stale; it fails
// only the gate of the case's owner.
func TestExchangeRecordingChangedIsStale(t *testing.T) {
	p := newPlant(t)
	c := p.exchangeCase("echo", recording("6869"))
	c.Input.Frames = recording("686a")
	path := p.put(c)
	for _, pkg := range []string{"", "X-91"} {
		got, err := p.suite(pkg).Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Gating() || !strings.Contains(got.Label(), "recording changed") || (got.StaleFailure() != "") != (pkg == "X-91") {
			t.Errorf("gate package %q: gating %v, label %q, failure %q", pkg, got.Gating(), got.Label(), got.StaleFailure())
		}
	}
}

// T-DIFF-6, the gate part through RunCases: the toy echo adapter passes the recorded exchange; a
// native frame that differs from expected fails the gating case (checked with a recording TB, as
// the test of the whole package process is T-P0-1).
func TestExchangeCaseThroughRunCases(t *testing.T) {
	p := newPlant(t)
	p.put(p.exchangeCase("echo", recording("6869")))
	p.put(p.exchangeCase("nonce", []goldenfile.RawFrame{{Dir: goldenfile.DirToBox, Data: "aabb"},
		{Dir: goldenfile.DirFromBox, Data: "aacc", LengthOnly: []goldenfile.Span{{Offset: 1, Length: 1, Reason: "random byte"}}}}))
	s := p.suite("")
	s.RunCases(t, "plantex")
	cases, err := s.LoadGroup("plantex")
	if err != nil || len(cases) != 2 {
		t.Fatalf("cases: %d, %v", len(cases), err)
	}
	rec := &recordingTB{TB: t}
	goldenfile.Compare(rec, cases[0], goldenfile.Output{Kind: goldenfile.EncNone, Frames: []goldenfile.Frame{
		{Dir: goldenfile.DirToBox, Data: []byte("hi")}, {Dir: goldenfile.DirFromBox, Data: []byte("ho")}}})
	if len(rec.errors) != 1 || !strings.Contains(rec.errors[0], "frame 2 data") {
		t.Errorf("a native frame 2 that differs: %v, want one error naming frame 2", rec.errors)
	}
}

// recordingTB records the errors of Compare instead of failing the test.
type recordingTB struct {
	testing.TB
	errors []string
}

func (r *recordingTB) Helper()             {}
func (r *recordingTB) Logf(string, ...any) {}
func (r *recordingTB) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}
