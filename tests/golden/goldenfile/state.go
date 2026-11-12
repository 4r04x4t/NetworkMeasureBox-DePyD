package goldenfile

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// caseState is what the suite worked out for a case: whether it gates, its label in reports and,
// for a stale case in the gate of the package that owns the change, why it fails.
type caseState struct {
	gating    bool
	label     string
	staleFail string
}

// Gating reports whether a native difference fails the test (section 4, 5.5).
func (c *Case) Gating() bool { return c.state.gating }

// Label is the case's state in reports: its verdict, "open", or "open (stale: ...)".
func (c *Case) Label() string { return c.state.label }

// StaleFailure is the reason a stale case fails the gate under NMB_GATE_PACKAGE, or "".
func (c *Case) StaleFailure() string { return c.state.staleFail }

// Path is the file the case was loaded from.
func (c *Case) Path() string { return c.path }

// stateOf applies section 4 rule 6: a stale case is reported as open and gates nowhere, except
// that it fails in the gate of the package that proves the changed or new entry (reasons a, b) or
// that owns the case (reason c).
func (s *Suite) stateOf(c *Case) caseState {
	reasons, responsible := s.staleness(c)
	if len(reasons) > 0 {
		st := caseState{label: "open (stale: " + strings.Join(reasons, "; ") + ")"}
		if s.cfg.GatePackage != "" && contains(responsible, s.cfg.GatePackage) {
			st.staleFail = fmt.Sprintf("stale case fails the gate of %s until it is reviewed again: %s", s.cfg.GatePackage, strings.Join(reasons, "; "))
		}
		return st
	}
	if c.Review.Verdict == VerdictOpen {
		return caseState{label: VerdictOpen}
	}
	return caseState{gating: true, label: c.Review.Verdict}
}

// staleness returns the reasons a case is stale and the packages each reason makes responsible.
func (s *Suite) staleness(c *Case) (reasons, responsible []string) {
	for _, id := range c.Review.CheckedKF {
		e, ok := s.register.Entries[id]
		if ok && e.Hash != c.Review.RegisterHashes[id] {
			reasons = append(reasons, "a "+id+" changed")
			responsible = append(responsible, firstPackage(e))
		}
	}
	for _, id := range s.register.EntriesNaming(c.Owner) {
		if !contains(c.Review.CheckedKF, id) {
			reasons = append(reasons, "b new entry "+id)
			responsible = append(responsible, firstPackage(s.register.Entries[id]))
		}
	}
	if reason := pythonStale(c); reason != "" {
		reasons = append(reasons, reason)
		responsible = append(responsible, c.Owner)
	}
	return reasons, responsible
}

func firstPackage(e FaultEntry) string {
	if len(e.Packages) == 0 {
		return ""
	}
	return e.Packages[0]
}

// pythonStale is reason c: the python field (for an exchange, its recording) no longer has the
// hash the reviewer saw. A case that has never been reviewed (open, no hash) is open, not stale; a
// reviewed case without the hash is refused by the loader (rule 7).
func pythonStale(c *Case) string {
	if c.Review.PythonSHA256 == nil {
		return ""
	}
	h, ok, err := ReferenceSHA256(c)
	switch {
	case !ok:
		return ""
	case (err != nil || h != *c.Review.PythonSHA256) && c.Input.Kind == KindExchange:
		return "c recording changed since the review"
	case err != nil || h != *c.Review.PythonSHA256:
		return "c python field changed since the review"
	}
	return ""
}

// reference is the Python side of a case in comparable form: its python run, or, for an exchange,
// the recording (frames only: no output and no error). ok is false when there is no single one.
func reference(c *Case) (Observed, bool) {
	if c.Input.Kind == KindExchange {
		return Observed{Encoding: EncNone, Frames: c.Input.Frames}, true
	}
	if c.Python == nil || c.Python.Run == nil {
		return Observed{}, false
	}
	return ObservedOfPython(c.Python.Run, c.ErrorKinds), true
}

// Validate checks the rules that need the groups table, the register, the proposal list and the
// input folder (T-CASE-1, T-REV-2, T-REV-3).
func (s *Suite) Validate(c *Case) error {
	g, ok := s.groups.ByName[c.Group]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", c.Group)
	}
	if c.Owner != g.Owner {
		return fmt.Errorf("owner %s, but groups.tsv gives group %s to %s", c.Owner, g.Name, g.Owner)
	}
	if c.path != "" {
		if err := s.checkPathMatchesID(c); err != nil {
			return err
		}
	}
	if err := checkInputAgainstGroup(&c.Input, g); err != nil {
		return err
	}
	if err := CheckInputFiles(filepath.Join(s.cfg.Golden, inputsDir), &c.Input); err != nil {
		return err
	}
	for _, check := range []func(*Case, *Group) error{s.checkFaultsExist, checkNotFrozen} {
		if err := check(c, g); err != nil {
			return err
		}
	}
	return nil
}

// ValidateInput checks a differential input of group as the loader checks a case's input (brief
// section 9: "every input file is decoded by the same strict loader as a case"): the kind, call,
// patches, sinks and local-time rule of the group, and every input file below the golden folder's
// inputs/ with no symbolic link anywhere in its path (verifier F-05a round 3, blocking 2 and
// minor 2).
func (s *Suite) ValidateInput(group string, in *RawInput) error {
	g, ok := s.groups.ByName[group]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", group)
	}
	if err := checkInputAgainstGroup(in, g); err != nil {
		return err
	}
	return CheckInputFiles(filepath.Join(s.cfg.Golden, inputsDir), in)
}

func (s *Suite) checkPathMatchesID(c *Case) error {
	rel, err := filepath.Rel(filepath.Join(s.cfg.Golden, casesDir), c.path)
	if err != nil || filepath.ToSlash(rel) != c.ID+".json" {
		return fmt.Errorf("case id %q does not match its file name", c.ID)
	}
	return nil
}

// checkInputAgainstGroup: the kind and the call belong to the group; a patch names only a listed
// constant; the sinks only listed fakes; the local-time rule of 5.3 point 4.
func checkInputAgainstGroup(in *RawInput, g *Group) error {
	if !contains(g.Kinds, in.Kind) {
		return fmt.Errorf("input kind %s is not a kind of group %s", in.Kind, g.Name)
	}
	name := in.Call
	if in.Kind == KindCommand {
		name = in.Command
	}
	if in.Kind != KindExchange && !contains(g.Calls, name) {
		return fmt.Errorf("%q is not in the call list of group %s", name, g.Name)
	}
	for _, p := range in.Patch {
		if !contains(g.Patch, p.Module+"."+p.Name) {
			return fmt.Errorf("patch %s.%s is not listed for group %s in groups.tsv", p.Module, p.Name, g.Name)
		}
	}
	if err := checkSinksAllowed(in.Sinks, g); err != nil {
		return err
	}
	return checkLocalTime(in, g)
}

func checkSinksAllowed(sk *Sinks, g *Group) error {
	if sk == nil {
		return nil
	}
	used := map[string]bool{"which": sk.Which != nil, "run": sk.Answers != nil, "write": sk.Writes != nil}
	for kind, on := range used {
		if on && !contains(g.Sinks, kind) {
			return fmt.Errorf("sink %s is not listed for group %s", kind, g.Name)
		}
	}
	return nil
}

func checkLocalTime(in *RawInput, g *Group) error {
	arg, local := g.LocalTime[in.Call]
	if in.Kind != KindCall {
		return nil
	}
	if !local && in.Zone != "" {
		return fmt.Errorf("call %s is not a local-time call of groups.tsv, so it must not declare zone", in.Call)
	}
	if !local {
		return nil
	}
	// The time argument is naive ISO text (5.3 point 4): a date, or a date and a time without an
	// offset, passed to Python as it is; any other form could carry its own zone or mean "now". A
	// missing or null argument is Python's "now, in local time", the path that needs a declared zone.
	v := in.Args[arg]
	text, isText := v.(string)
	switch {
	case v == nil && in.Zone == "":
		return fmt.Errorf("local-time call %s needs its time argument %s as naive ISO text, or a declared zone", in.Call, arg)
	case v != nil && (!isText || !reNaiveISO.MatchString(text)):
		return fmt.Errorf("local-time call %s: time argument %s must be naive ISO text (YYYY-MM-DD, or YYYY-MM-DDTHH:MM[:SS[.ffffff]] without an offset)", in.Call, arg)
	}
	return nil
}

// CheckInputFiles checks that every input file of in exists below the folder inputs
// (tests/golden/inputs/) and that no part of its path below inputs is a symbolic link; a tree's
// own entries are checked by whoever copies or reads it.
func CheckInputFiles(inputs string, in *RawInput) error {
	for _, field := range []string{"db", "file", "meminfo", "tree"} {
		rel := map[string]string{"db": in.DB, "file": in.File, "meminfo": in.Meminfo, "tree": in.Tree}[field]
		if rel == "" {
			continue
		}
		if err := checkInputFile(inputs, field, rel, field == "tree"); err != nil {
			return err
		}
	}
	return nil
}

func checkInputFile(inputs, field, rel string, dir bool) error {
	if err := checkInputPath(field, rel); err != nil {
		return err
	}
	p := inputs
	for _, part := range strings.Split(rel, "/") {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("input %s %q: %w", field, rel, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("input %s %q: %s is a symbolic link", field, rel, p)
		}
	}
	info, _ := os.Lstat(p)
	if dir != info.IsDir() || (!dir && !info.Mode().IsRegular()) {
		return fmt.Errorf("input %s %q must be a regular %s", field, rel, map[bool]string{true: "folder", false: "file"}[dir])
	}
	return nil
}

// checkFaultsExist is T-REV-2: every KF id is a heading of the register with all hashed fields,
// every proposal id is in the brief's list.
func (s *Suite) checkFaultsExist(c *Case, _ *Group) error {
	ids := append(append([]string{}, c.Review.KF...), c.Review.CheckedKF...)
	sort.Strings(ids)
	for _, id := range ids {
		if strings.HasPrefix(id, "F05-P") {
			if !s.proposals[id] {
				return fmt.Errorf("proposal %s is not in the brief's list", id)
			}
			continue
		}
		e, ok := s.register.Entries[id]
		if !ok {
			return fmt.Errorf("%s is not an entry of the register", id)
		}
		if !e.Complete {
			return fmt.Errorf("register entry %s misses or repeats a hashed field", id)
		}
	}
	return nil
}

// checkNotFrozen is T-REV-3 (REQ-RM-1169) and its counterpart: python_wrong whose expected equals
// python freezes a fault; same whose expected differs from python is not "same".
//
// A case whose python field changed since the review is stale (rule 6 c), not wrong: the review
// was made on the python field it saw, so this check applies only while that field is unchanged.
// The Python side of an exchange is its recording (5.1, 5.5), so an exchange case is held against
// input.frames; a "same" exchange must then carry the recording itself as expected.frames, its
// length-only fields included, because a masked comparison would let expected differ inside them.
func checkNotFrozen(c *Case, _ *Group) error {
	v := c.Review.Verdict
	if (v != VerdictPythonWrong && v != VerdictSame) || pythonStale(c) != "" {
		return nil
	}
	ref, ok := reference(c)
	if !ok {
		return fmt.Errorf("verdict %s needs a captured python field", v)
	}
	diffs := CompareObserved(ObservedOfExpected(c.Expected), ref)
	switch {
	case v == VerdictPythonWrong && len(diffs) == 0:
		return fmt.Errorf("python_wrong, but expected equals python: a known fault frozen (REQ-RM-1169)")
	case v == VerdictSame && len(diffs) != 0:
		return fmt.Errorf("verdict same, but expected differs from python: %s", diffs[0])
	case v == VerdictSame && c.Input.Kind == KindExchange && !sameFrames(c.Expected.Frames, c.Input.Frames):
		return fmt.Errorf("verdict same on an exchange, but expected.frames is not the recording of input.frames (bytes and length-only fields)")
	}
	return nil
}

func sameFrames(a, b []RawFrame) bool {
	ha, errA := canonicalSHA256(a)
	hb, errB := canonicalSHA256(b)
	return errA == nil && errB == nil && ha == hb
}
