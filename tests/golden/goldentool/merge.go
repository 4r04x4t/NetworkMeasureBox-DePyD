package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"nmb/tests/golden/goldenfile"
)

// runResult is what the Python driver writes for one run (tests/golden/capture/driver.py).
type runResult struct {
	Run        goldenfile.RunID     `json:"run"`
	Python     goldenfile.PythonRun `json:"python"`
	Violations []goldenfile.Event   `json:"violations"`
	Modules    []string             `json:"modules"`
	Versions   map[string]string    `json:"versions"`
	ChildHook  *bool                `json:"child_hook"`
	Flags      map[string]any       `json:"flags,omitempty"`
}

func readRun(path string) (*runResult, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > goldenfile.MaxFileBytes*16 {
		return nil, fmt.Errorf("%s: run result above 16 MiB", path)
	}
	var r runResult
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if r.Python.Log == nil || r.Python.Events == nil {
		return nil, fmt.Errorf("%s: python.log and python.events must be lists", path)
	}
	return &r, nil
}

// readRuns reads the four runs and fails on a run that was not hermetic or whose child hook did
// not load (3.8): nothing of it is used.
func readRuns(paths []string) ([]*runResult, error) {
	var runs []*runResult
	for _, p := range paths {
		r, err := readRun(p)
		if err != nil {
			return nil, err
		}
		if len(r.Violations) > 0 {
			v := r.Violations[0]
			return nil, errExit{exitNotSealed, fmt.Sprintf("run %s/%d not hermetic: %s %s (%d events outside the allow list)", r.Run.Zone, r.Run.Seed, v.Event, v.Arg, len(r.Violations))}
		}
		if r.ChildHook != nil && !*r.ChildHook {
			return nil, errExit{exitNotSealed, fmt.Sprintf("run %s/%d: child hook not loaded (no events file from the child)", r.Run.Zone, r.Run.Seed)}
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// pythonOf joins the runs: one output when all agree, otherwise runs_differ with the distinct
// outputs in the order of their first run (5.3 point 4).
func pythonOf(runs []*runResult) (*goldenfile.Python, bool, error) {
	var keys []string
	groups := map[string]*goldenfile.RunOutput{}
	for _, r := range runs {
		tree, err := goldenfile.ToTree(r.Python)
		if err != nil {
			return nil, false, err
		}
		key, _ := goldenfile.CanonicalLine(tree)
		g, ok := groups[string(key)]
		if !ok {
			g = &goldenfile.RunOutput{Python: r.Python}
			groups[string(key)] = g
			keys = append(keys, string(key))
		}
		g.Runs = append(g.Runs, r.Run)
	}
	if len(keys) == 1 {
		run := groups[keys[0]].Python
		return &goldenfile.Python{Run: &run}, false, nil
	}
	var out []goldenfile.RunOutput
	for _, k := range keys {
		out = append(out, *groups[k])
	}
	return &goldenfile.Python{Differ: out}, true, nil
}

// cmdMerge writes the python and provenance fields of a case from four runs; review and expected
// are never touched (section 4 rule 7). A changed python field of a reviewed case is marked in
// provenance.stale.
func cmdMerge(args []string, out io.Writer) error {
	if len(args) != 6 {
		return fmt.Errorf("want CASE PROVENANCE and four runs")
	}
	data, err := readFile(args[0])
	if err != nil {
		return err
	}
	c, err := goldenfile.ParseCase(data)
	if err != nil {
		return err
	}
	prov, err := readProvenance(args[1])
	if err != nil {
		return err
	}
	runs, err := readRuns(args[2:])
	if err != nil {
		return err
	}
	py, differ, err := pythonOf(runs)
	if err != nil {
		return err
	}
	if err := applyCapture(c, py, prov, runs); err != nil {
		return err
	}
	if err := writeCase(args[0], c); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %s\n", c.ID, captureSummary(c, differ))
	if differ {
		return errExit{exitRunsDiffer, fmt.Sprintf("%s: the four runs differ; recorded as python.runs_differ for a reviewer", c.ID)}
	}
	return nil
}

func readProvenance(path string) (goldenfile.Provenance, error) {
	var p goldenfile.Provenance
	data, err := readFile(path)
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(data, &p)
}

func applyCapture(c *goldenfile.Case, py *goldenfile.Python, prov goldenfile.Provenance, runs []*runResult) error {
	prov.Python = runs[0].Versions["python"]
	prov.SQLite = runs[0].Versions["sqlite"]
	prov.Runs = nil
	for _, r := range runs {
		prov.Runs = append(prov.Runs, r.Run)
	}
	prov.Stale = nil
	if c.Provenance != nil {
		prov.Stale = c.Provenance.Stale
	}
	if c.Python != nil {
		before, err := goldenfile.PythonSHA256(c.Python)
		if err != nil {
			return err
		}
		after, err := goldenfile.PythonSHA256(py)
		if err != nil {
			return err
		}
		if before != after && c.Review.PythonSHA256 != nil {
			prov.Stale = &goldenfile.Stale{Since: time.Now().UTC().Format("2006-01-02"), PreviousPythonSHA256: before}
		}
	}
	c.Python, c.Provenance = py, &prov
	return nil
}

func captureSummary(c *goldenfile.Case, differ bool) string {
	switch {
	case differ:
		return "runs differ"
	case c.Provenance.Stale != nil:
		return "python changed since the review (provenance.stale set; review untouched)"
	}
	return "captured"
}

func writeCase(path string, c *goldenfile.Case) error {
	data, err := goldenfile.EncodeCase(c)
	if err != nil {
		return err
	}
	if _, err := goldenfile.ParseCase(data); err != nil {
		return fmt.Errorf("the merged case would not load: %w", err)
	}
	tmp := path + ".tmp"
	if err := writeFile(tmp, data); err != nil {
		return err
	}
	return rename(tmp, path)
}

// cmdPythonLine turns the four runs of one differential input file into the protocol line of side
// python (its id is the file's name); the exception type goes through errorKindsOf.
func cmdPythonLine(args []string, out io.Writer) error {
	if len(args) != 6 {
		return fmt.Errorf("want GROUP INPUTFILE and four runs")
	}
	s, err := suite()
	if err != nil {
		return err
	}
	g, ok := s.Groups().ByName[args[0]]
	if !ok {
		return fmt.Errorf("group %q is not in groups.tsv", args[0])
	}
	id := filepath.Base(args[1])
	errorKinds, err := errorKindsOf(s, g, args[1])
	if err != nil {
		return err
	}
	runs, err := readRuns(args[2:])
	if err != nil {
		return err
	}
	py, differ, err := pythonOf(runs)
	if err != nil {
		return err
	}
	if differ {
		return errExit{exitRunsDiffer, fmt.Sprintf("%s: the four Python runs differ", id)}
	}
	o := goldenfile.ObservedOfPython(py.Run, errorKinds)
	line := &goldenfile.Line{ID: id, Side: "python", ErrorKind: o.ErrKind, Log: o.Log, Events: py.Run.Events,
		Output: goldenfile.LineOutput{Output: o.Output, Encoding: o.Encoding, Calls: o.Calls, Frames: o.Frames}}
	enc, err := goldenfile.EncodeLine(line)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", enc)
	return err
}

// errorKindsOf is the table that maps a Python exception type of an input file to a native error
// kind: for the input of a case of the group (the file of its name holding its input, as
// differential.sh --cases writes it), the case's own error_kinds, as the case's python side is
// read in the gate (brief 5.5: "mapped ... by a table in the case"; verifier F-05a round 3, minor
// 3); for any other input, the group's errors column.
func errorKindsOf(s *goldenfile.Suite, g *goldenfile.Group, inFile string) (map[string]string, error) {
	raw, err := goldenfile.ReadInput(filepath.Dir(inFile), filepath.Base(inFile))
	if err != nil {
		return nil, err
	}
	cases, err := s.LoadGroup(g.Name)
	if err != nil {
		return nil, err
	}
	id := g.Name + "/" + strings.TrimSuffix(filepath.Base(inFile), ".json")
	for _, c := range cases {
		if c.ID != id {
			continue
		}
		same, err := sameInput(raw, c)
		if err != nil || same {
			return c.ErrorKinds, err
		}
	}
	return g.Errors, nil
}
