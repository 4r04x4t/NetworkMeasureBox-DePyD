package goldenfile

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// diffFlags are the flags of the differential use (5.5). They must be registered before the test
// binary parses its command line, so they are package state, set only by the flag package.
type diffFlags struct {
	in, out, kinds *string
}

var differential = diffFlags{
	in:    flag.String("nmb.diff.in", "", "differential input folder (inside build/differential/)"),
	out:   flag.String("nmb.diff.out", "", "differential output file (inside build/differential/)"),
	kinds: flag.String("nmb.diff.kinds", "", "write the adapter's --kinds line to this file (inside build/differential/)"),
}

// Cases loads and validates the cases of a group from the repository; a bad file fails t.
func Cases(t testing.TB, group string) []*Case {
	t.Helper()
	s := mustSuite(t)
	cases, err := s.LoadGroup(group)
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func mustSuite(t testing.TB) *Suite {
	t.Helper()
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSuite(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// RunCases is the gate use: every case of the group through the registered adapter.
func RunCases(t *testing.T, group string) {
	t.Helper()
	mustSuite(t).RunCases(t, group)
}

// RunCases runs every case of the group of this suite through the registered adapter. Gating
// cases fail on a difference or on a missing native result; open and stale cases are run and
// reported; a stale case fails in the gate of the package responsible for it (section 4 rule 6).
func (s *Suite) RunCases(t *testing.T, group string) {
	t.Helper()
	cases, err := s.LoadGroup(group)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := lookup(group)
	if !ok {
		t.Fatalf("goldenfile: no adapter registered for group %s", group)
	}
	inputs := filepath.Join(s.cfg.Golden, inputsDir)
	for _, c := range cases {
		t.Run(strings.TrimPrefix(c.ID, group+"/"), func(t *testing.T) {
			runOne(t, a, c, inputs)
		})
	}
	t.Logf("group %s: %d cases", group, len(cases))
}

func runOne(t *testing.T, a Adapter, c *Case, inputs string) {
	t.Helper()
	if c.state.staleFail != "" {
		t.Error(c.state.staleFail)
	}
	in := InputOf(c.ID, &c.Input, inputs)
	if !accepts(a, in) {
		report(t, c, fmt.Sprintf("no native result: the adapter does not accept %s %s", in.Kind, callName(in)))
		return
	}
	out, err := a.Run(in)
	if err != nil {
		report(t, c, fmt.Sprintf("no native result: %v", err))
		return
	}
	Compare(t, c, out)
}

func callName(in Input) string {
	if in.Kind == KindCommand {
		return in.Command
	}
	return in.Call
}

// report fails a gating case and logs any other.
func report(t testing.TB, c *Case, msg string) {
	t.Helper()
	if c.state.gating {
		t.Errorf("%s [%s]: %s", c.ID, c.state.label, msg)
		return
	}
	t.Logf("%s [%s, not gating]: %s", c.ID, c.state.label, msg)
}

// Compare compares a native output with the case's expected output (5.5) and records the result:
// an error for a gating case, a log line for an open or stale one. A case without expected
// output (open) is reported as such.
func Compare(t testing.TB, c *Case, got Output) {
	t.Helper()
	if c.Expected == nil {
		t.Logf("%s [%s]: no expected output yet", c.ID, c.state.label)
		return
	}
	obs, err := ObservedOfOutput(got)
	if err != nil {
		report(t, c, err.Error())
		return
	}
	for _, d := range CompareObserved(ObservedOfExpected(c.Expected), obs) {
		report(t, c, d.String())
	}
}

// RunDifferential is the differential use: without -nmb.diff.in it skips (not a gating case);
// with it, every input file of the folder goes through the adapter and one protocol line per
// input is written to -nmb.diff.out.
func RunDifferential(t *testing.T, group string) {
	t.Helper()
	in, out, kinds := *differential.in, *differential.out, *differential.kinds
	if in == "" && out == "" && kinds == "" {
		t.Skip("no differential inputs")
	}
	root, err := RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	a, ok := lookup(group)
	if !ok {
		t.Fatalf("goldenfile: no adapter registered for group %s", group)
	}
	if kinds != "" {
		if err := writeKinds(a, root, kinds); err != nil {
			t.Fatal(err)
		}
		return
	}
	// Every input is checked as the loader checks a case's input of the group (brief section 9),
	// with the same rules goldentool stage applies to the Python side.
	s := mustSuite(t)
	check := func(raw *RawInput) error { return s.ValidateInput(group, raw) }
	if err := runProtocol(a, "go", root, in, out, check); err != nil {
		t.Fatal(err)
	}
}

func writeKinds(a Adapter, root, file string) error {
	path, err := InsideDiffDir(root, file)
	if err != nil {
		return err
	}
	line, err := KindsLine(a)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(line, '\n'), 0o600)
}

// ErrUsage marks a differential call with bad paths or inputs (exit 2 of the protocol).
var ErrUsage = errors.New("goldenfile: differential usage")
